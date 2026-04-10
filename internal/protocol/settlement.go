package protocol

import (
	"fmt"
	"log"

	"github.com/shopspring/decimal"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type SettlementExecutor struct {
	settlementRepo *repository.ProtocolSettlementRepository
	wsManager      *WSManager
}

func NewSettlementExecutor(settlementRepo *repository.ProtocolSettlementRepository, wsManager *WSManager) *SettlementExecutor {
	return &SettlementExecutor{settlementRepo: settlementRepo, wsManager: wsManager}
}

// ExecuteBuySettlement runs after a buy reservation is confirmed.
// This service is the exchange. The client bought stock from us.
func (e *SettlementExecutor) ExecuteBuySettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string, bankID uint64) {
	// Try WebSocket first
	if e.wsManager != nil && e.wsManager.IsBankConnected(bankID) {
		e.wsManager.SendToBank(bankID, WSEvent{
			Event: "receive_stock",
			Data: ReceiveStockRequest{
				ReservationID: settlement.ReservationID,
				OrderID:       settlement.OrderID,
				Ticker:        settlement.Ticker,
				Quantity:      settlement.Quantity,
				Price:         settlement.Price,
				TotalCost:     settlement.TotalCost,
				Type:          "delivery",
			},
		})
		_ = e.settlementRepo.UpdateStatus(settlement.ID, "stock_delivered")
		log.Printf("settlement %d: stock delivered via WebSocket", settlement.ID)
		return
	}

	// Fall back to REST
	client := NewClient(counterpartyURL, counterpartyKey)

	err := client.DeliverStock(ReceiveStockRequest{
		ReservationID: settlement.ReservationID,
		OrderID:       settlement.OrderID,
		Ticker:        settlement.Ticker,
		Quantity:      settlement.Quantity,
		Price:         settlement.Price,
		TotalCost:     settlement.TotalCost,
		Type:          "delivery",
	})
	if err != nil {
		log.Printf("WARN: settlement %d: stock delivery failed: %v", settlement.ID, err)
		_ = e.settlementRepo.UpdateStatus(settlement.ID, "settlement_failed")
		return
	}
	_ = e.settlementRepo.UpdateStatus(settlement.ID, "stock_delivered")
	log.Printf("settlement %d: stock delivered, awaiting payment", settlement.ID)
}

// ExecuteSellSettlement runs when a client sold stock to this exchange.
func (e *SettlementExecutor) ExecuteSellSettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string) {
	client := NewClient(counterpartyURL, counterpartyKey)

	err := client.SendPayment(ReceivePaymentRequest{
		ReservationID: settlement.ReservationID,
		OrderID:       settlement.OrderID,
		Amount:        settlement.TotalCost,
		Currency:      "USD",
		Type:          "payment",
	})
	if err != nil {
		log.Printf("WARN: settlement %d: payment delivery failed: %v", settlement.ID, err)
		_ = e.settlementRepo.UpdateStatus(settlement.ID, "settlement_failed")
		return
	}
	_ = e.settlementRepo.UpdateStatus(settlement.ID, "settled")
	log.Printf("settlement %d: fully settled", settlement.ID)
}

// CompensateBuySettlement reverses a failed buy settlement.
func (e *SettlementExecutor) CompensateBuySettlement(settlement *model.ProtocolSettlement, counterpartyURL, counterpartyKey string) {
	client := NewClient(counterpartyURL, counterpartyKey)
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
func (e *SettlementExecutor) CreateSettlement(reservationID, orderID *uint64, direction, ticker string, quantity int64, price decimal.Decimal, counterpartyURL string) (*model.ProtocolSettlement, error) {
	settlement := &model.ProtocolSettlement{
		ReservationID:   reservationID,
		OrderID:         orderID,
		Direction:       direction,
		Ticker:          ticker,
		Quantity:        quantity,
		Price:           price,
		TotalCost:       price.Mul(decimal.NewFromInt(quantity)),
		CounterpartyURL: counterpartyURL,
		Status:          "confirming",
	}
	if err := e.settlementRepo.Create(settlement); err != nil {
		return nil, fmt.Errorf("create settlement: %w", err)
	}
	return settlement, nil
}
