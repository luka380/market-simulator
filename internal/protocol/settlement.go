package protocol

import (
	"fmt"
	"log"
	"net/http"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type SettlementExecutor struct {
	settlementRepo *repository.ProtocolSettlementRepository
	wsManager      *WSManager
	httpClient     *http.Client
}

func NewSettlementExecutor(settlementRepo *repository.ProtocolSettlementRepository, wsManager *WSManager, httpClient *http.Client) *SettlementExecutor {
	return &SettlementExecutor{settlementRepo: settlementRepo, wsManager: wsManager, httpClient: httpClient}
}

// Settle delivers what the exchange owes for a confirmed reservation: stock when
// the client bought, payment when it sold. It pushes over WebSocket when the
// bank is connected and calls the REST callback otherwise. Run it in a goroutine.
func (e *SettlementExecutor) Settle(settlement *model.ProtocolSettlement, counterpartyKey string, bankID uint64) {
	if settlement.Direction == "sell" {
		e.ExecuteSellSettlement(settlement, settlement.CounterpartyURL, counterpartyKey, bankID)
		return
	}
	e.ExecuteBuySettlement(settlement, settlement.CounterpartyURL, counterpartyKey, bankID)
}

// advance moves a settlement out of "confirming". A buyer may pay before the
// delivery call returns, and that later state must not be overwritten.
func (e *SettlementExecutor) advance(settlement *model.ProtocolSettlement, status string) {
	if _, err := e.settlementRepo.Transition(settlement.ID, []string{"confirming"}, status); err != nil {
		log.Printf("WARN: settlement %d: could not record %s: %v", settlement.ID, status, err)
		return
	}
	log.Printf("settlement %d: %s", settlement.ID, status)
}

// deliver sends one settlement event over WebSocket or, failing that, REST.
func (e *SettlementExecutor) deliver(settlement *model.ProtocolSettlement, bankID uint64, event WSEvent, viaREST func() error, done string) {
	if e.wsManager != nil && e.wsManager.IsBankConnected(bankID) {
		e.wsManager.SendToBank(bankID, event)
		e.advance(settlement, done)
		return
	}
	if err := viaREST(); err != nil {
		log.Printf("WARN: settlement %d: %s failed: %v", settlement.ID, event.Event, err)
		e.advance(settlement, "settlement_failed")
		return
	}
	e.advance(settlement, done)
}

// ExecuteBuySettlement delivers stock to a client that bought from this
// exchange. The settlement then waits for RecordPayment.
func (e *SettlementExecutor) ExecuteBuySettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string, bankID uint64) {
	delivery := ReceiveStockRequest{
		ReservationID: settlement.ReservationID,
		OrderID:       settlement.OrderID,
		Ticker:        settlement.Ticker,
		Quantity:      settlement.Quantity,
		Price:         settlement.Price,
		TotalCost:     settlement.TotalCost,
		Type:          "delivery",
	}
	e.deliver(settlement, bankID, WSEvent{Event: "receive_stock", Data: delivery},
		func() error { return NewClient(e.httpClient, counterpartyURL, counterpartyKey).DeliverStock(delivery) }, "stock_delivered")
}

// ExecuteSellSettlement pays a client that sold stock to this exchange.
func (e *SettlementExecutor) ExecuteSellSettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string, bankID uint64) {
	payment := ReceivePaymentRequest{
		ReservationID: settlement.ReservationID,
		OrderID:       settlement.OrderID,
		Amount:        settlement.TotalCost,
		Currency:      "USD",
		Type:          "payment",
	}
	e.deliver(settlement, bankID, WSEvent{Event: "receive_payment", Data: payment},
		func() error { return NewClient(e.httpClient, counterpartyURL, counterpartyKey).SendPayment(payment) }, "settled")
}

// RecordPayment completes a buy settlement when the client pays for the stock.
// The caller must have checked that the reservation belongs to the client.
func (e *SettlementExecutor) RecordPayment(reservationID uint64, amount decimal.Decimal) error {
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
	ok, err := e.settlementRepo.Transition(settlement.ID, []string{"confirming", "stock_delivered"}, "settled")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("settlement of reservation %d is not awaiting payment", reservationID)
	}
	log.Printf("settlement %d: settled", settlement.ID)
	return nil
}

// CompensateBuySettlement reverses a failed buy settlement.
func (e *SettlementExecutor) CompensateBuySettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string) {
	client := NewClient(e.httpClient, counterpartyURL, counterpartyKey)
	if settlement.Status == "stock_delivered" {
		err := client.DeliverStock(ReceiveStockRequest{
			ReservationID: settlement.ReservationID,
			OrderID:       settlement.OrderID,
			Ticker:        settlement.Ticker,
			Quantity:      settlement.Quantity,
			Price:         settlement.Price,
			TotalCost:     settlement.TotalCost,
			Type:          "reversal",
		})
		if err != nil {
			log.Printf("WARN: settlement %d: compensation reversal failed: %v", settlement.ID, err)
		}
	}
	_ = e.settlementRepo.UpdateStatus(settlement.ID, "settlement_failed")
}

// CreateSettlement creates a new settlement record.
func (e *SettlementExecutor) CreateSettlement(reservationID, orderID *uint64, direction, ticker string, quantity int64, totalCost decimal.Decimal, counterpartyURL string) (*model.ProtocolSettlement, error) {
	settlement := &model.ProtocolSettlement{
		ReservationID:   reservationID,
		OrderID:         orderID,
		Direction:       direction,
		Ticker:          ticker,
		Quantity:        quantity,
		Price:           totalCost.DivRound(decimal.NewFromInt(quantity), 8), // average over all matches
		TotalCost:       totalCost,
		CounterpartyURL: counterpartyURL,
		Status:          "confirming",
	}
	if err := e.settlementRepo.Create(settlement); err != nil {
		return nil, fmt.Errorf("create settlement: %w", err)
	}
	return settlement, nil
}
