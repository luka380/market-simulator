package protocol

import (
	"log"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
)

// TradeFeed pushes executed trades to WebSocket clients. Register its Publish
// method with the matching engine so that every trade is announced, whatever
// caused it.
type TradeFeed struct {
	db      *gorm.DB
	manager *WSManager
}

// NewTradeFeed creates a feed that broadcasts through the given manager.
func NewTradeFeed(db *gorm.DB, manager *WSManager) *TradeFeed {
	return &TradeFeed{db: db, manager: manager}
}

// Publish sends "trade" and "price_update" to the exchange's subscribers and
// "order_fill" to each bank whose order took part.
func (f *TradeFeed) Publish(trade model.Trade) {
	if !f.manager.HasConnections() {
		return
	}

	var listing model.Listing
	if err := f.db.First(&listing, trade.ListingID).Error; err != nil {
		log.Printf("WARN: trade feed: load listing %d: %v", trade.ListingID, err)
		return
	}
	ticker := f.ticker(&listing)
	f.manager.BroadcastToExchange(listing.ExchangeID, WSEvent{Event: "trade", Data: map[string]interface{}{
		"listing_id": trade.ListingID, "ticker": ticker,
		"price": trade.Price, "quantity": trade.Quantity, "executed_at": trade.ExecutedAt,
	}}, ticker)
	f.manager.BroadcastToExchange(listing.ExchangeID, WSEvent{Event: "price_update", Data: map[string]interface{}{
		"listing_id": trade.ListingID, "ticker": ticker,
		"price": trade.Price, "high": listing.High, "low": listing.Low, "change": listing.Change,
	}}, ticker)

	var fills []model.BankOrderFill
	if err := f.db.Preload("BankOrder").Where("trade_id = ?", trade.ID).Find(&fills).Error; err != nil {
		log.Printf("WARN: trade feed: load fills of trade %d: %v", trade.ID, err)
		return
	}
	for _, fill := range fills {
		order := fill.BankOrder
		f.manager.SendToBank(order.BankID, WSEvent{Event: "order_fill", Data: map[string]interface{}{
			"order_id": order.ID,
			"fill": OrderFill{
				Price: fill.Price, Quantity: fill.Quantity, TotalCost: fill.TotalCost, FilledAt: fill.FilledAt,
			},
			"order_status":       order.Status,
			"filled_quantity":    order.FilledQuantity,
			"remaining_quantity": order.Quantity - order.FilledQuantity,
		}})
	}
}

func (f *TradeFeed) ticker(listing *model.Listing) string {
	table, ok := map[string]string{
		"stock": "stocks", "futures": "futures_contracts", "forex": "forex_pairs", "option": "options",
	}[listing.SecurityType]
	if !ok {
		return ""
	}
	var ticker string
	f.db.Table(table).Select("ticker").Where("id = ?", listing.SecurityID).Scan(&ticker)
	return ticker
}
