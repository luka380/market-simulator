package protocol

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

// What a settlement message can say about stock or money. The protocol calls a
// delivery of money a payment.
const (
	MessageDelivery = "delivery"
	MessagePayment  = "payment"
	MessageReversal = "reversal"
)

// ErrSettlementFailed refuses stock or money for a settlement that has failed.
var ErrSettlementFailed = errors.New("the settlement has failed and was reversed")

// SettlementExecutor exchanges stock and money with clients: for a reservation
// before the market trades, and for each fill of an order with a callback_url
// right after it. If a client does not do its part in time, the exchange undoes
// what was done and tells the client to do the same.
type SettlementExecutor struct {
	market         *service.MarketService
	settlementRepo *repository.ProtocolSettlementRepository
	externalRepo   *repository.ExternalExchangeRepository
	wsManager      *WSManager
	httpClient     *http.Client
	timeout        time.Duration
}

func NewSettlementExecutor(
	market *service.MarketService,
	settlementRepo *repository.ProtocolSettlementRepository,
	externalRepo *repository.ExternalExchangeRepository,
	wsManager *WSManager,
	httpClient *http.Client,
	timeout time.Duration,
) *SettlementExecutor {
	return &SettlementExecutor{
		market: market, settlementRepo: settlementRepo, externalRepo: externalRepo,
		wsManager: wsManager, httpClient: httpClient, timeout: timeout,
	}
}

// Listen makes the executor settle the fills of orders. Call it before trading
// starts.
func (e *SettlementExecutor) Listen(engine *orderbook.Engine) {
	engine.OnSettlement(e.timeout, func(settlements []model.ProtocolSettlement) {
		for _, settlement := range settlements {
			e.report(&settlement)
			go e.deliver(&settlement)
		}
	})
}

// Start accepts the confirmation of a reservation. A buyer gets its stock in the
// background and has to pay for it. A seller has to deliver first.
func (e *SettlementExecutor) Start(bankID, reservationID uint64, callbackURL string) error {
	settlement, err := e.market.StartSettlement(bankID, reservationID, callbackURL, e.timeout)
	if err != nil {
		return err
	}
	e.report(settlement)
	if settlement.Direction == "buy" {
		go e.deliver(settlement)
	}
	return nil
}

// deliver sends the exchange's part where it comes first: stock to a buyer, or
// the money for a filled sell order. Then the client has to do its part.
func (e *SettlementExecutor) deliver(settlement *model.ProtocolSettlement) {
	message, next := MessageDelivery, model.SettlementStockDelivered
	if settlement.Direction == "sell" {
		message, next = MessagePayment, model.SettlementPaymentSent
	}
	if _, err := e.send(settlement, message); err != nil {
		e.fail(settlement, err.Error())
		return
	}
	advanced, err := e.settlementRepo.Advance(settlement, next, model.SettlementConfirming)
	if err != nil {
		log.Printf("WARN: settlement %d: sent, but not recorded: %v", settlement.ID, err)
	} else if advanced {
		log.Printf("settlement %d: %s, waiting for the client", settlement.ID, next)
		e.report(settlement)
	}
}

// pay sends the money for stock that a client delivered for its reservation. The
// market trades when the client has accepted it.
func (e *SettlementExecutor) pay(settlement *model.ProtocolSettlement) {
	if _, err := e.send(settlement, MessagePayment); err != nil {
		e.fail(settlement, err.Error())
		return
	}
	// If this fails, the settlement stays open and FailOverdue reverses it.
	if err := e.confirm(settlement); err != nil {
		log.Printf("WARN: settlement %d: paid, but the trade failed: %v", settlement.ID, err)
	}
}

// confirm makes the trades of a reservation.
func (e *SettlementExecutor) confirm(settlement *model.ProtocolSettlement) error {
	ended, err := e.market.Confirm(settlement.BankID, *settlement.ReservationID)
	if err == nil {
		e.completed(settlement, ended)
	}
	return err
}

// completed reports that a client has done its part, and the settlements that
// ended with it.
func (e *SettlementExecutor) completed(settlement *model.ProtocolSettlement, ended []model.ProtocolSettlement) {
	if len(ended) == 0 {
		settlement.Status = model.SettlementPaymentReceived
		if settlement.Direction == "sell" {
			settlement.Status = model.SettlementStockReceived
		}
		log.Printf("settlement %d: %s, waiting for the other side of the trade", settlement.ID, settlement.Status)
		e.report(settlement)
	}
	for _, s := range ended {
		log.Printf("settlement %d: settled", s.ID)
		e.report(&s)
	}
}

// fail ends a settlement and everything that depends on it, and tells the
// clients to undo what they received. If it has ended in the meantime, nothing
// happens.
func (e *SettlementExecutor) fail(settlement *model.ProtocolSettlement, reason string) {
	ended, err := e.market.FailSettlement(settlement)
	if err != nil {
		log.Printf("WARN: settlement %d: failed (%s), but not undone: %v", settlement.ID, reason, err)
		return
	}
	for _, s := range ended {
		log.Printf("WARN: settlement %d: failed and undone: %s", s.ID, reason)
		e.report(&s)
		// Without an answer nobody knows whether the client received the delivery,
		// so the reversal is always sent.
		go e.reverse(&s)
	}
}

// The times between attempts to send a reversal double from the first to the
// last value. Together the attempts cover about half a day. The first value is
// longer than a call can take.
const (
	firstReversalWait   = 15 * time.Second
	longestReversalWait = time.Hour
	maxReversalAttempts = 20
)

func reversalWait(attemptsBefore int) time.Duration {
	if attemptsBefore >= 8 {
		return longestReversalWait
	}
	return min(firstReversalWait<<attemptsBefore, longestReversalWait)
}

// reverse makes one attempt to tell the client to undo what it received. Our own
// books were restored when the settlement failed; nothing here changes them. If
// an answer gets lost, the client sees the message again and recognises it by
// its reservation or settlement.
func (e *SettlementExecutor) reverse(settlement *model.ProtocolSettlement) {
	claimed, err := e.settlementRepo.ClaimReversal(settlement, reversalWait(settlement.ReversalAttempts))
	if err != nil {
		log.Printf("WARN: settlement %d: prepare reversal: %v", settlement.ID, err)
	}
	if !claimed {
		return // another goroutine is sending it, or it has ended
	}
	accepted, err := e.send(settlement, MessageReversal)
	switch {
	case err == nil && accepted:
		e.endReversal(settlement, "accepted")
	case settlement.ReversalAttempts+1 >= maxReversalAttempts:
		log.Printf("WARN: settlement %d: reversal was never accepted, giving up", settlement.ID)
		e.endReversal(settlement, "abandoned")
	case err != nil:
		log.Printf("WARN: settlement %d: reversal not delivered, will be repeated: %v", settlement.ID, err)
	}
}

func (e *SettlementExecutor) endReversal(settlement *model.ProtocolSettlement, status string) {
	if err := e.settlementRepo.EndReversal(settlement.ID, status); err != nil {
		log.Printf("WARN: settlement %d: reversal %s, but not recorded: %v", settlement.ID, status, err)
	}
}

// ReversalReceived ends the repetition of a reversal that was sent over a
// WebSocket, where only the client can tell that it arrived.
func (e *SettlementExecutor) ReversalReceived(bankID uint64, ref SettlementReference) {
	settlements, err := e.find(bankID, ref)
	if err != nil {
		return // nothing of this bank
	}
	for i := range settlements {
		if settlements[i].ReversalStatus == "pending" {
			e.endReversal(&settlements[i], "accepted")
			if ref.SettlementID == nil {
				return // one message answers for one settlement
			}
		}
	}
}

// RetryReversals repeats every reversal that is due. It does not wait for the
// answers.
func (e *SettlementExecutor) RetryReversals() error {
	due, err := e.settlementRepo.DueReversals()
	if err != nil {
		return err
	}
	for _, settlement := range due {
		go e.reverse(&settlement)
	}
	return nil
}

// report tells a connected client how far its settlement is.
func (e *SettlementExecutor) report(settlement *model.ProtocolSettlement) {
	e.wsManager.SendToBank(settlement.BankID, WSEvent{Event: "settlement_update", Data: map[string]any{
		"settlement_id": settlement.ID, "reservation_id": settlement.ReservationID, "order_id": settlement.OrderID, "status": settlement.Status,
	}})
}

// send pushes one message over WebSocket when the bank is connected and calls
// its REST callback otherwise. Only a REST call says that the client accepted
// the message. Everything about a purchase is said about its stock, everything
// about a sale about its money.
func (e *SettlementExecutor) send(settlement *model.ProtocolSettlement, kind string) (accepted bool, err error) {
	client := NewClient(e.httpClient, settlement.CounterpartyURL, keyFor(e.externalRepo, settlement.BankID))
	ref := SettlementReference{ReservationID: settlement.ReservationID, OrderID: settlement.OrderID, SettlementID: &settlement.ID}

	if settlement.Direction == "sell" {
		payment := ReceivePaymentRequest{SettlementReference: ref, Amount: settlement.TotalCost, Currency: Currency, Type: kind}
		if e.wsManager.SendToBank(settlement.BankID, WSEvent{Event: "receive_payment", Data: payment}) {
			return false, nil
		}
		err = client.SendPayment(payment)
		return err == nil, err
	}
	stock := ReceiveStockRequest{
		SettlementReference: ref,
		Ticker:              settlement.Ticker,
		Quantity:            settlement.Quantity,
		Price:               settlement.Price,
		TotalCost:           settlement.TotalCost,
		Type:                kind,
	}
	if e.wsManager.SendToBank(settlement.BankID, WSEvent{Event: "receive_stock", Data: stock}) {
		return false, nil
	}
	err = client.DeliverStock(stock)
	return err == nil, err
}

// Currency is what all prices and payments are in.
const Currency = "USD"

// find returns the settlements of a bank that a message can be about.
func (e *SettlementExecutor) find(bankID uint64, ref SettlementReference) ([]model.ProtocolSettlement, error) {
	var found []model.ProtocolSettlement
	switch {
	case ref.ReservationID != nil:
		settlement, err := e.settlementRepo.GetByReservationID(*ref.ReservationID)
		if err == nil {
			found = append(found, *settlement)
		}
	case ref.OrderID != nil:
		settlements, err := e.settlementRepo.ByOrder(bankID, *ref.OrderID)
		if err != nil {
			return nil, err
		}
		found = settlements
	default:
		return nil, errors.New("reservation_id or order_id is required, it says what the message is about")
	}
	found = slices.DeleteFunc(found, func(s model.ProtocolSettlement) bool {
		return s.BankID != bankID || (ref.SettlementID != nil && s.ID != *ref.SettlementID)
	})
	if len(found) == 0 {
		return nil, errors.New("there is no such settlement")
	}
	return found, nil
}

// States describes the settlements of a reservation or order, oldest first.
func (e *SettlementExecutor) States(bankID uint64, ref SettlementReference) []SettlementState {
	settlements, err := e.find(bankID, ref)
	if err != nil {
		return nil // there are none
	}
	states := make([]SettlementState, 0, len(settlements))
	for _, s := range settlements {
		states = append(states, SettlementState{SettlementID: s.ID, Status: s.Status, Quantity: s.Quantity, Price: s.Price, TotalCost: s.TotalCost})
	}
	return states
}

// due returns the settlement that a client wants to do its part of. If an order
// has several, it is the oldest one that is open and fits.
func (e *SettlementExecutor) due(bankID uint64, ref SettlementReference, direction string, fits func(*model.ProtocolSettlement) error) (*model.ProtocolSettlement, error) {
	candidates, err := e.find(bankID, ref)
	if err != nil {
		return nil, err
	}
	var problem error
	for i := range candidates {
		s := &candidates[i]
		switch {
		case s.Direction != direction:
			err = errors.New("the settlement goes in the other direction")
		case s.Status == model.SettlementFailed:
			err = ErrSettlementFailed
		case s.Done || s.Ended():
			err = fmt.Errorf("the client has done its part of settlement %d already", s.ID)
		default:
			err = fits(s)
		}
		if err == nil {
			return s, nil
		}
		if problem == nil {
			problem = err
		}
	}
	return nil, problem
}

// RecordPayment completes a purchase when the client pays for the stock.
func (e *SettlementExecutor) RecordPayment(bankID uint64, req *ReceivePaymentRequest) error {
	settlement, err := e.due(bankID, req.SettlementReference, "buy", func(s *model.ProtocolSettlement) error {
		if req.Currency != Currency {
			return fmt.Errorf("payments have to be in %s", Currency)
		}
		if !req.Amount.Equal(s.TotalCost) {
			return fmt.Errorf("payment of %s does not match the amount due, %s", req.Amount, s.TotalCost)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if settlement.ReservationID != nil {
		err = e.confirm(settlement)
	} else {
		err = e.completeOrder(settlement)
	}
	if err != nil {
		return fmt.Errorf("payment not accepted: %w", err)
	}
	return nil
}

// RecordStock takes the stock that a client sells. For a reservation the money
// follows, for an order the client has it already.
func (e *SettlementExecutor) RecordStock(bankID uint64, req *ReceiveStockRequest) error {
	settlement, err := e.due(bankID, req.SettlementReference, "sell", func(s *model.ProtocolSettlement) error {
		if (req.Ticker != s.Ticker && repository.PairTicker(req.Ticker) != s.Ticker) || req.Quantity != s.Quantity {
			return fmt.Errorf("delivery of %d %s does not match what is due, %d %s", req.Quantity, req.Ticker, s.Quantity, s.Ticker)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if settlement.ReservationID == nil {
		if err := e.completeOrder(settlement); err != nil {
			return fmt.Errorf("stock not accepted: %w", err)
		}
		return nil
	}
	advanced, err := e.settlementRepo.Advance(settlement, model.SettlementStockReceived, model.SettlementConfirming)
	if err != nil {
		return err
	}
	if advanced { // otherwise the client repeated a delivery that is being paid
		log.Printf("settlement %d: stock received, paying", settlement.ID)
		e.report(settlement)
		go e.pay(settlement)
	}
	return nil
}

func (e *SettlementExecutor) completeOrder(settlement *model.ProtocolSettlement) error {
	ended, err := e.market.CompleteOrderSettlement(settlement)
	if err == nil {
		e.completed(settlement, ended)
	}
	return err
}

// FailOverdue fails every settlement that has passed its deadline: the client
// did not do its part, or the service stopped before the settlement ended.
func (e *SettlementExecutor) FailOverdue() error {
	overdue, err := e.settlementRepo.Overdue()
	if err != nil {
		return err
	}
	for i := range overdue {
		e.fail(&overdue[i], "not completed in time")
	}
	return nil
}

// StartTimeoutLoop calls FailOverdue and RetryReversals every few seconds until
// ctx ends.
func (e *SettlementExecutor) StartTimeoutLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := e.FailOverdue(); err != nil {
				log.Printf("WARN: overdue settlements: %v", err)
			}
			if err := e.RetryReversals(); err != nil {
				log.Printf("WARN: repeat reversals: %v", err)
			}
		case <-ctx.Done():
			return
		}
	}
}
