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
	go e.settle(settlement, bankID)
	return nil
}

// settle sends what the exchange owes: stock when the client buys, payment when
// it sells. A sale is complete then; a purchase waits for RecordPayment.
func (e *SettlementExecutor) settle(settlement *model.ProtocolSettlement, bankID uint64) {
	if err := e.send(settlement, bankID, messageDelivery); err != nil {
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
		return
	}
	delivered, err := e.settlementRepo.MarkDelivered(settlement.ID)
	if err != nil {
		log.Printf("WARN: settlement %d: could not record the delivery: %v", settlement.ID, err)
	} else if delivered {
		log.Printf("settlement %d: stock delivered, waiting for payment", settlement.ID)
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
	// Without an answer nobody knows whether the client received the delivery,
	// so the reversal is always sent.
	go func() {
		if err := e.send(settlement, bankID, messageReversal); err != nil {
			log.Printf("WARN: settlement %d: reversal not delivered: %v", settlement.ID, err)
		}
	}()
}

// send pushes one message over WebSocket when the bank is connected and calls
// its REST callback otherwise.
func (e *SettlementExecutor) send(settlement *model.ProtocolSettlement, bankID uint64, kind string) error {
	// Banks that registered an exchange of their own received a key for it.
	key := ""
	if ext, err := e.externalRepo.FindByBankID(bankID); err == nil {
		key = ext.ProtocolKey
	}
	client := NewClient(e.httpClient, settlement.CounterpartyURL, key)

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
		if e.wsManager.IsBankConnected(bankID) {
			e.wsManager.SendToBank(bankID, WSEvent{Event: "receive_payment", Data: payment})
			return nil
		}
		return client.SendPayment(payment)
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
	if e.wsManager.IsBankConnected(bankID) {
		e.wsManager.SendToBank(bankID, WSEvent{Event: "receive_stock", Data: stock})
		return nil
	}
	return client.DeliverStock(stock)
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

// StartTimeoutLoop calls FailOverdue every few seconds until ctx ends.
func (e *SettlementExecutor) StartTimeoutLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := e.FailOverdue(); err != nil {
				log.Printf("WARN: overdue settlements: %v", err)
			}
		case <-ctx.Done():
			return
		}
	}
}
