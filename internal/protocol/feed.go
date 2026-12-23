package protocol

import (
	"log"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
)

// Feed tells clients what happens in the market. Every trade, whatever caused
// it, reaches Publish through the matching engine, so none can be missed.
type Feed struct {
	db       *gorm.DB
	listings *repository.ListingRepository
	book     *repository.OrderBookRepository
	manager  *WSManager
	webhooks *Webhooks
}

// NewFeed creates a feed that sends events through the manager and fills to the
// callback addresses of orders.
func NewFeed(db *gorm.DB, manager *WSManager, webhooks *Webhooks) *Feed {
	return &Feed{
		db: db, listings: repository.NewListingRepository(db), book: repository.NewOrderBookRepository(db),
		manager: manager, webhooks: webhooks,
	}
}

// Listen registers the feed with the matching engine.
func (f *Feed) Listen(engine *orderbook.Engine) {
	engine.OnTrade(f.Publish)
	engine.OnPriceChange(f.PricesChanged)
	engine.OnBookChange(f.BookChanged)
	engine.OnOrderStatus(func(order model.BankOrder) { f.orderStatus(&order, order.Status, order.FilledQuantity) })
}

// Publish sends "trade" and "price_update" to the exchange's subscribers and
// tells each bank whose order took part about its fill.
func (f *Feed) Publish(trade model.Trade) {
	if f.manager.HasConnections() {
		f.announce(trade)
	}

	var fills []model.BankOrderFill
	if err := f.db.Preload("BankOrder").Where("trade_id = ?", trade.ID).Order("id").Find(&fills).Error; err != nil {
		log.Printf("WARN: feed: load fills of trade %d: %v", trade.ID, err)
		return
	}
	for _, fill := range fills {
		f.orderFilled(fill)
	}
}

func (f *Feed) announce(trade model.Trade) {
	var listing model.Listing
	if err := f.db.First(&listing, trade.ListingID).Error; err != nil {
		log.Printf("WARN: feed: load listing %d: %v", trade.ListingID, err)
		return
	}
	ticker := f.listings.Ticker(&listing)
	f.manager.BroadcastToExchange(listing.ExchangeID, WSEvent{Event: "trade", Data: map[string]any{
		"listing_id": trade.ListingID, "ticker": ticker,
		"price": trade.Price, "quantity": trade.Quantity, "executed_at": trade.ExecutedAt,
	}}, ticker)
	f.priceUpdate(&listing, ticker)
}

// PricesChanged reports prices that moved because the order books did.
func (f *Feed) PricesChanged(listings []model.Listing) {
	if !f.manager.HasSubscribers("price_update") {
		return
	}
	tickers, err := f.listings.Tickers(listings...)
	if err != nil {
		log.Printf("WARN: feed: load tickers: %v", err)
		return
	}
	for i := range listings {
		f.priceUpdate(&listings[i], tickers[listings[i].ID])
	}
}

func (f *Feed) priceUpdate(listing *model.Listing, ticker string) {
	f.manager.BroadcastToExchange(listing.ExchangeID, WSEvent{Event: "price_update", Data: map[string]any{
		"listing_id": listing.ID, "ticker": ticker,
		"price": listing.Price, "high": listing.High, "low": listing.Low, "volume": listing.Volume, "change": listing.Change,
	}}, ticker)
}

// orderFilled reports one fill with the state of the order right after it. The
// order itself may be further already, if it met several counterparties at once.
func (f *Feed) orderFilled(fill model.BankOrderFill) {
	order := fill.BankOrder
	var filled int64
	if err := f.db.Model(&model.BankOrderFill{}).Where("bank_order_id = ? AND id <= ?", order.ID, fill.ID).
		Select("COALESCE(SUM(quantity), 0)").Scan(&filled).Error; err != nil {
		log.Printf("WARN: feed: load fills of order %d: %v", order.ID, err)
		return
	}
	message := OrderFillWebhook{
		OrderID:           order.ID,
		Fill:              OrderFill{Price: fill.Price, Quantity: fill.Quantity, TotalCost: fill.TotalCost, FilledAt: fill.FilledAt},
		OrderStatus:       "partial",
		FilledQuantity:    filled,
		RemainingQuantity: order.Quantity - filled,
	}
	if filled >= order.Quantity {
		message.OrderStatus = "filled"
	}
	f.manager.SendToBank(order.BankID, WSEvent{Event: "order_fill", Data: message})
	if order.CallbackURL != "" {
		f.webhooks.Send(order.BankID, order.CallbackURL, message)
	}
	if message.OrderStatus == "filled" {
		f.orderStatus(&order, "filled", filled)
	}
}

// orderStatus reports that an order has ended or lost a fill.
func (f *Feed) orderStatus(order *model.BankOrder, status string, filled int64) {
	f.manager.SendToBank(order.BankID, WSEvent{Event: "order_status", Data: map[string]any{
		"order_id": order.ID, "status": status, "filled_quantity": filled, "remaining_quantity": order.Quantity - filled,
	}})
}

// ReservationExpired reports a reservation that was not confirmed in time.
func (f *Feed) ReservationExpired(res model.Reservation) {
	f.manager.SendToBank(res.BankID, WSEvent{Event: "reservation_expired", Data: map[string]any{
		"reservation_id": res.ID, "status": res.Status,
	}})
}

// BookChanged reports the new quantities of changed price levels. The engine
// calls it while the listing is locked, so the book cannot change meanwhile.
func (f *Feed) BookChanged(listingID uint64, changes []orderbook.BookChange) {
	if !f.manager.HasSubscribers("orderbook_update") {
		return
	}
	var listing model.Listing
	if err := f.db.First(&listing, listingID).Error; err != nil {
		log.Printf("WARN: feed: load listing %d: %v", listingID, err)
		return
	}
	ticker := f.listings.Ticker(&listing)
	for _, change := range changes {
		total, err := f.book.QuantityAt(listingID, change.Side, change.Price)
		if err != nil {
			log.Printf("WARN: feed: load book of listing %d: %v", listingID, err)
			return
		}
		action := "update"
		if total == 0 {
			action = "remove"
		} else if total == change.Delta {
			action = "add" // nothing was offered at this price before
		}
		f.manager.BroadcastToExchange(listing.ExchangeID, WSEvent{Event: "orderbook_update", Data: map[string]any{
			"listing_id": listingID, "ticker": ticker, "side": change.Side,
			"price": change.Price, "total_quantity": total, "action": action,
		}}, ticker)
	}
}
