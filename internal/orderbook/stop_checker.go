package orderbook

import (
	"errors"
	"fmt"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// CheckAndTriggerStops triggers the stop orders of a listing whose condition is
// met by its price: a buy stop when the price has risen to the stop price, a sell
// stop when it has fallen to it. A stop order then becomes a market order and a
// stop-limit order a limit order. Called by the simulation loop each tick. An
// order that fails stays as it is and is tried again in the next tick.
func (e *Engine) CheckAndTriggerStops(listingID uint64) ([]model.Trade, error) {
	mu := e.getLock(listingID)
	mu.Lock()
	defer mu.Unlock()

	price, err := e.MarketPrice(listingID)
	if err != nil || price.IsZero() {
		return nil, err
	}
	waiting, err := e.obRepo.GetStopOrders(listingID)
	if err != nil {
		return nil, err
	}
	var trades []model.Trade
	var problems []error
	for i := range waiting {
		if !triggered(&waiting[i], price) {
			continue
		}
		m := &matched{book: e.NewBookChanges()}
		if err := e.db.Transaction(func(tx *gorm.DB) error { return e.trigger(tx, waiting[i].ID, m) }); err != nil {
			problems = append(problems, fmt.Errorf("stop order %d: %w", waiting[i].ID, err))
			continue
		}
		e.publish(listingID, m)
		trades = append(trades, m.trades...)
	}
	return trades, errors.Join(problems...)
}

func triggered(order *model.OrderBookEntry, price decimal.Decimal) bool {
	if order.StopPrice == nil {
		return false
	}
	if order.Direction == "bid" {
		return price.GreaterThanOrEqual(*order.StopPrice)
	}
	return price.LessThanOrEqual(*order.StopPrice)
}

// trigger replaces a stop order by the order that it becomes.
func (e *Engine) trigger(tx *gorm.DB, id uint64, m *matched) error {
	var stop model.OrderBookEntry
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&stop, id).Error; err != nil || stop.Status != "active" {
		return err
	}
	stop.Status = "triggered"
	if err := repository.SaveVersioned(tx, &stop); err != nil {
		return err
	}
	order := &model.OrderBookEntry{
		ListingID:         stop.ListingID,
		Direction:         stop.Direction,
		OrderType:         "market",
		Quantity:          stop.RemainingQuantity,
		RemainingQuantity: stop.RemainingQuantity,
		AllOrNone:         stop.AllOrNone,
		AgentID:           stop.AgentID,
		BankOrderID:       stop.BankOrderID,
		Settles:           stop.Settles,
		Status:            "active",
	}
	if stop.OrderType == "stop_limit" {
		order.OrderType, order.Price = "limit", stop.Price
	}
	return e.submit(tx, order, m)
}
