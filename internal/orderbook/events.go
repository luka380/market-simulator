package orderbook

import (
	"log"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
)

// BookChange is a change of the quantity on offer at one price.
type BookChange struct {
	Side  string // "bid" or "ask"
	Price decimal.Decimal
	Delta int64
}

// OnTrade registers a listener that receives every committed trade, whatever
// caused it: an agent, a bank order, a triggered stop or a confirmed
// reservation. Call it before trading starts.
func (e *Engine) OnTrade(listener func(model.Trade)) {
	e.onTrade = append(e.onTrade, listener)
}

// OnBookChange registers a listener for committed changes of the visible order
// book. Call it before trading starts.
func (e *Engine) OnBookChange(listener func(listingID uint64, changes []BookChange)) {
	e.onBookChange = append(e.onBookChange, listener)
}

// OnOrderStatus registers a listener for bank orders whose status changed other
// than through a fill: they were cancelled or a fill was undone. Call it before
// trading starts.
func (e *Engine) OnOrderStatus(listener func(model.BankOrder)) {
	e.onOrderStatus = append(e.onOrderStatus, listener)
}

// OnPriceChange registers a listener for listings whose price changed without a
// trade. Call it before trading starts.
func (e *Engine) OnPriceChange(listener func([]model.Listing)) {
	e.onPriceChange = append(e.onPriceChange, listener)
}

// SetPrices stores the new prices of listings whose order book has changed and
// tells the listeners. The figures of the trading day follow the price.
func (e *Engine) SetPrices(listings []model.Listing) error {
	if err := e.listingRepo.UpdatePrices(listings); err != nil {
		return err
	}
	if len(listings) > 0 {
		for _, listener := range e.onPriceChange {
			listener(listings)
		}
	}
	return nil
}

// PublishTrades updates the listing's price and notifies the trade listeners.
// Call it after the trades are committed, while holding the listing's lock.
func (e *Engine) PublishTrades(trades []model.Trade) {
	for _, trade := range trades {
		if err := e.UpdateListingPrice(trade.ListingID, trade.Price, trade.Quantity); err != nil {
			log.Printf("WARN: update price of listing %d: %v", trade.ListingID, err)
		}
		for _, listener := range e.onTrade {
			listener(trade)
		}
	}
}

// PublishOrderStatus notifies the listeners after the change is committed.
func (e *Engine) PublishOrderStatus(order model.BankOrder) {
	for _, listener := range e.onOrderStatus {
		listener(order)
	}
}

// BookChanges collects what a transaction does to the visible order book. Pass
// each entry to Before and After its change, and call Publish after the commit
// while holding the listing's lock.
type BookChanges struct {
	engine *Engine
	list   []BookChange
}

// NewBookChanges starts an empty collection.
func (e *Engine) NewBookChanges() *BookChanges { return &BookChanges{engine: e} }

// Before notes an entry as it was, After as it is now. A new entry has no Before.
func (b *BookChanges) Before(entry *model.OrderBookEntry) { b.add(entry, -1) }
func (b *BookChanges) After(entry *model.OrderBookEntry)  { b.add(entry, 1) }

func (b *BookChanges) add(entry *model.OrderBookEntry, sign int64) {
	if entry.Status != "active" || entry.OrderType != "limit" || entry.Price == nil || entry.AllOrNone || entry.RemainingQuantity <= 0 {
		return // not visible
	}
	delta := sign * entry.RemainingQuantity
	for i := range b.list {
		if c := &b.list[i]; c.Side == entry.Direction && c.Price.Equal(*entry.Price) {
			c.Delta += delta
			return
		}
	}
	b.list = append(b.list, BookChange{Side: entry.Direction, Price: *entry.Price, Delta: delta})
}

// Publish reports the price levels whose quantity is different now.
func (b *BookChanges) Publish(listingID uint64) {
	changed := make([]BookChange, 0, len(b.list))
	for _, c := range b.list {
		if c.Delta != 0 {
			changed = append(changed, c)
		}
	}
	if len(changed) > 0 {
		for _, listener := range b.engine.onBookChange {
			listener(listingID, changed)
		}
	}
}
