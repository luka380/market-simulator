package orderbook

import (
	"log"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// CheckAndTriggerStops scans a listing's stop/stop-limit orders and triggers any
// whose conditions are met by the current market price. Called by the simulation
// loop each tick.
//
// Stop order behavior:
// - Buy stop: triggers when marketPrice >= stopPrice → becomes market order
// - Sell stop: triggers when marketPrice <= stopPrice → becomes market order
// - Buy stop-limit: triggers when marketPrice >= stopPrice → becomes limit order at Price
// - Sell stop-limit: triggers when marketPrice <= stopPrice → becomes limit order at Price
func (e *Engine) CheckAndTriggerStops(listingID uint64) ([]model.Trade, error) {
	// A bank must not be able to cancel its order between the two steps below.
	mu := e.getLock(listingID)
	mu.Lock()
	defer mu.Unlock()

	marketPrice, err := e.MarketPrice(listingID)
	if err != nil {
		return nil, err
	}
	if marketPrice.IsZero() {
		return nil, nil // no price reference, can't trigger
	}

	stopOrders, err := e.obRepo.GetStopOrders(listingID)
	if err != nil {
		return nil, err
	}

	var allTrades []model.Trade
	for i := range stopOrders {
		order := &stopOrders[i]
		if order.StopPrice == nil {
			continue
		}

		triggered := false
		if order.Direction == "bid" {
			// Buy stop: triggers when price rises to/above stop price
			triggered = marketPrice.GreaterThanOrEqual(*order.StopPrice)
		} else {
			// Sell stop: triggers when price falls to/below stop price
			triggered = marketPrice.LessThanOrEqual(*order.StopPrice)
		}

		if !triggered {
			continue
		}

		// Convert the stop order
		if order.OrderType == "stop" {
			// Stop → market order
			order.OrderType = "market"
			order.Price = nil // market orders have no price
		} else if order.OrderType == "stop_limit" {
			// Stop-limit → limit order (Price already set from original order)
			order.OrderType = "limit"
		}
		order.Status = "triggered"

		// Cancel the old entry and create a new one for matching
		// We need to update the original to "triggered" status, then submit a fresh entry
		if err := repository.SaveVersioned(e.db, order); err != nil {
			continue // cancelled in the meantime
		}

		// Create a new entry for matching based on the triggered order
		newEntry := &model.OrderBookEntry{
			ListingID:         order.ListingID,
			Direction:         order.Direction,
			OrderType:         order.OrderType,
			Price:             order.Price,
			Quantity:          order.RemainingQuantity,
			RemainingQuantity: order.RemainingQuantity,
			AllOrNone:         order.AllOrNone,
			AgentID:           order.AgentID,
			BankOrderID:       order.BankOrderID,
			Settles:           order.Settles,
			Status:            "active",
		}

		_, trades, err := e.submitLocked(newEntry)
		if err != nil {
			log.Printf("WARN: triggered stop order %d rejected: %v", order.ID, err)
			continue
		}
		allTrades = append(allTrades, trades...)
	}

	return allTrades, nil
}
