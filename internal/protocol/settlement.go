package protocol

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

// The two things a settlement message can say about stock or money.
const (
	messageDelivery = "delivery"
	messageReversal = "reversal"
)

// SettlementExecutor exchanges stock and payment with a client that confirmed a
// reservation. The market trades only when that has worked. If it fails or the
// client does not pay in time, the reservation is released and the client is
// told to undo what it received.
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

// Start accepts the confirmation of a reservation and settles it in the
// background.
func (e *SettlementExecutor) Start(bankID, reservationID uint64, callbackURL string) error {
	settlement, err := e.market.StartSettlement(bankID, reservationID, callbackURL, e.timeout)
	if err != nil {
		return err
	}
	e.report(settlement, bankID, settlement.Status)
	go e.settle(settlement, bankID)
	return nil
}

// settle sends what the exchange owes: stock when the client buys, payment when
// it sells. A sale is complete then; a purchase waits for RecordPayment.
func (e *SettlementExecutor) settle(settlement *model.ProtocolSettlement, bankID uint64) {
	if _, err := e.send(settlement, bankID, messageDelivery); err != nil {
		e.fail(settlement, bankID, err.Error())
		return
	}
	if settlement.Direction == "sell" {
		// If this fails, the settlement stays open and FailOverdue reverses it.
		if err := e.market.Confirm(bankID, *settlement.ReservationID); err != nil {
			log.Printf("WARN: settlement %d: paid, but the trade failed: %v", settlement.ID, err)
			return
		}
		log.Printf("settlement %d: settled", settlement.ID)
		e.report(settlement, bankID, "settled")
		return
	}
	delivered, err := e.settlementRepo.MarkDelivered(settlement.ID)
	if err != nil {
		log.Printf("WARN: settlement %d: could not record the delivery: %v", settlement.ID, err)
	} else if delivered {
		log.Printf("settlement %d: stock delivered, waiting for payment", settlement.ID)
		e.report(settlement, bankID, "stock_delivered")
	}
}

// fail releases the reservation and tells the client to undo what it received.
// If the settlement has ended in the meantime, nothing happens.
func (e *SettlementExecutor) fail(settlement *model.ProtocolSettlement, bankID uint64, reason string) {
	if err := e.market.ReleaseSettlement(bankID, *settlement.ReservationID); err != nil {
		log.Printf("WARN: settlement %d: failed (%s), but not released: %v", settlement.ID, reason, err)
		return
	}
	log.Printf("WARN: settlement %d: failed and released: %s", settlement.ID, reason)
	e.report(settlement, bankID, "settlement_failed")
	// Without an answer nobody knows whether the client received the delivery,
	// so the reversal is always sent.
	go e.reverse(settlement, bankID)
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
// its reservation.
func (e *SettlementExecutor) reverse(settlement *model.ProtocolSettlement, bankID uint64) {
	claimed, err := e.settlementRepo.ClaimReversal(settlement, reversalWait(settlement.ReversalAttempts))
	if err != nil {
		log.Printf("WARN: settlement %d: prepare reversal: %v", settlement.ID, err)
	}
	if !claimed {
		return // another goroutine is sending it, or it has ended
	}
	accepted, err := e.send(settlement, bankID, messageReversal)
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
	if _, err := e.settlementRepo.EndReversal(*settlement.ReservationID, status); err != nil {
		log.Printf("WARN: settlement %d: reversal %s, but not recorded: %v", settlement.ID, status, err)
	}
}

// ReversalReceived ends the repetition of a reversal that was sent over a
// WebSocket, where only the client can tell that it arrived.
func (e *SettlementExecutor) ReversalReceived(bankID, reservationID uint64) {
	if _, _, err := e.market.GetReservation(bankID, reservationID); err != nil {
		return // not a reservation of this bank
	}
	if _, err := e.settlementRepo.EndReversal(reservationID, "accepted"); err != nil {
		log.Printf("WARN: reservation %d: reversal accepted, but not recorded: %v", reservationID, err)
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
		res, err := e.market.ReservationByID(*settlement.ReservationID)
		if err != nil {
			log.Printf("WARN: settlement %d: load reservation: %v", settlement.ID, err)
			continue
		}
		go e.reverse(&settlement, res.BankID)
	}
	return nil
}

// report tells a connected client how far its settlement is.
func (e *SettlementExecutor) report(settlement *model.ProtocolSettlement, bankID uint64, status string) {
	e.wsManager.SendToBank(bankID, WSEvent{Event: "settlement_update", Data: map[string]any{
		"settlement_id": settlement.ID, "reservation_id": settlement.ReservationID, "status": status,
	}})
}

// send pushes one message over WebSocket when the bank is connected and calls
// its REST callback otherwise. Only a REST call says that the client accepted
// the message.
func (e *SettlementExecutor) send(settlement *model.ProtocolSettlement, bankID uint64, kind string) (accepted bool, err error) {
	client := NewClient(e.httpClient, settlement.CounterpartyURL, keyFor(e.externalRepo, bankID))

	if settlement.Direction == "sell" {
		if kind == messageDelivery {
			kind = "payment" // the name of the protocol for a delivery of money
		}
		payment := ReceivePaymentRequest{
			ReservationID: settlement.ReservationID,
			OrderID:       settlement.OrderID,
			Amount:        settlement.TotalCost,
			Currency:      "USD",
			Type:          kind,
		}
		if e.wsManager.SendToBank(bankID, WSEvent{Event: "receive_payment", Data: payment}) {
			return false, nil
		}
		err = client.SendPayment(payment)
		return err == nil, err
	}
	stock := ReceiveStockRequest{
		ReservationID: settlement.ReservationID,
		OrderID:       settlement.OrderID,
		Ticker:        settlement.Ticker,
		Quantity:      settlement.Quantity,
		Price:         settlement.Price,
		TotalCost:     settlement.TotalCost,
		Type:          kind,
	}
	if e.wsManager.SendToBank(bankID, WSEvent{Event: "receive_stock", Data: stock}) {
		return false, nil
	}
	err = client.DeliverStock(stock)
	return err == nil, err
}

// RecordPayment completes a purchase when the client pays for the stock. The
// caller must have checked that the reservation belongs to the bank.
func (e *SettlementExecutor) RecordPayment(bankID, reservationID uint64, amount decimal.Decimal) error {
	settlement, err := e.settlementRepo.GetByReservationID(reservationID)
	if err != nil {
		return fmt.Errorf("no settlement for reservation %d", reservationID)
	}
	if settlement.Direction != "buy" {
		return fmt.Errorf("reservation %d is a sale, no payment is due from the seller", reservationID)
	}
	if !amount.Equal(settlement.TotalCost) {
		return fmt.Errorf("payment of %s does not match the amount due, %s", amount, settlement.TotalCost)
	}
	if err := e.market.Confirm(bankID, reservationID); err != nil {
		return fmt.Errorf("payment not accepted: %w", err)
	}
	log.Printf("settlement %d: settled", settlement.ID)
	e.report(settlement, bankID, "settled")
	return nil
}

// FailOverdue fails every settlement that has passed its deadline: the client
// did not pay, or the service stopped before the settlement ended.
func (e *SettlementExecutor) FailOverdue() error {
	overdue, err := e.market.OverdueSettlements()
	if err != nil {
		return err
	}
	for _, res := range overdue {
		settlement, err := e.settlementRepo.GetByReservationID(res.ID)
		if err != nil {
			log.Printf("WARN: load settlement of reservation %d: %v", res.ID, err)
			continue
		}
		e.fail(settlement, res.BankID, "not completed in time")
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
