package orderbook

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// Engine is the core order book matching engine. It provides a single SubmitOrder
// code path used by BOTH simulated agents and banks -- no privilege distinction.
// Concurrency safety is achieved through per-listing mutexes and DB-level
// SELECT FOR UPDATE within transactions.
type Engine struct {
	db          *gorm.DB
	obRepo      *repository.OrderBookRepository
	listingRepo *repository.ListingRepository
	agentRepo   *repository.AgentRepository
	locks       sync.Map // map[uint64]*sync.Mutex — per-listing locks

	// Listeners, called after a change is committed. See events.go.
	onTrade       []func(model.Trade)
	onBookChange  []func(listingID uint64, changes []BookChange)
	onOrderStatus []func(model.BankOrder)
	onPriceChange []func([]model.Listing)

	// For orders whose fills are settled with a bank. See settlement.go.
	settlementTimeout time.Duration
	onSettlement      func([]model.ProtocolSettlement)
}

// ErrCannotAfford means that an agent does not have the cash or the units for its
// order.
var ErrCannotAfford = errors.New("the agent does not have enough")

// priceScale is the number of decimals stored for prices (numeric(18,8)).
const priceScale = 8

// NewEngine creates a new matching engine.
func NewEngine(db *gorm.DB, obRepo *repository.OrderBookRepository, listingRepo *repository.ListingRepository, agentRepo *repository.AgentRepository) *Engine {
	return &Engine{db: db, obRepo: obRepo, listingRepo: listingRepo, agentRepo: agentRepo}
}

// getLock returns (or creates) a per-listing mutex so that only one match
// operation runs per listing at a time.
func (e *Engine) getLock(listingID uint64) *sync.Mutex {
	val, _ := e.locks.LoadOrStore(listingID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

// GetLock returns the per-listing mutex for external callers (e.g., MarketService).
func (e *Engine) GetLock(listingID uint64) *sync.Mutex {
	return e.getLock(listingID)
}

func (e *Engine) validateAndLockAgentBuy(tx *gorm.DB, agentID uint64, price decimal.Decimal, qty int64) error {
	agent, err := e.agentRepo.GetAgentForUpdate(tx, agentID)
	if err != nil {
		return fmt.Errorf("load agent: %w", err)
	}
	requiredCash := price.Mul(decimal.NewFromInt(qty))
	if agent.AvailableCash().LessThan(requiredCash) {
		return fmt.Errorf("%w: need %s in cash, available %s", ErrCannotAfford, requiredCash, agent.AvailableCash())
	}
	return e.agentRepo.LockCash(tx, agentID, requiredCash)
}

func (e *Engine) validateAndLockAgentSell(tx *gorm.DB, agentID uint64, listingID uint64, qty int64) error {
	available, err := e.availableUnits(tx, agentID, listingID)
	if err != nil {
		return err
	}
	if available < qty {
		return fmt.Errorf("%w: need %d units, available %d", ErrCannotAfford, qty, available)
	}
	return e.agentRepo.LockHolding(tx, agentID, listingID, qty)
}

func (e *Engine) settleAgentBuyFill(tx *gorm.DB, agentID uint64, fillPrice decimal.Decimal, fillQty int64, isMarketOrder bool, orderPrice *decimal.Decimal) error {
	fillCost := fillPrice.Mul(decimal.NewFromInt(fillQty))
	if isMarketOrder {
		return e.agentRepo.UpdateCashAndLock(tx, agentID, fillCost.Neg(), decimal.Zero)
	}
	lockedAmount := orderPrice.Mul(decimal.NewFromInt(fillQty))
	return e.agentRepo.UpdateCashAndLock(tx, agentID, fillCost.Neg(), lockedAmount.Neg())
}

func (e *Engine) settleAgentSellFill(tx *gorm.DB, agentID uint64, listingID uint64, fillPrice decimal.Decimal, fillQty int64, isMarketOrder bool) error {
	fillRevenue := fillPrice.Mul(decimal.NewFromInt(fillQty))
	if err := e.agentRepo.UpdateCashAndLock(tx, agentID, fillRevenue, decimal.Zero); err != nil {
		return err
	}
	lockDelta := int64(0)
	if !isMarketOrder {
		lockDelta = -fillQty
	}
	return e.agentRepo.UpdateHoldingQtyAndLock(tx, agentID, listingID, -fillQty, lockDelta)
}

func (e *Engine) upsertAgentHoldingInTx(tx *gorm.DB, agentID, listingID uint64, qty int64, price decimal.Decimal) error {
	var existing model.SimAgentHolding
	err := tx.Where("agent_id = ? AND listing_id = ?", agentID, listingID).First(&existing).Error
	if err != nil {
		return tx.Create(&model.SimAgentHolding{
			AgentID: agentID, ListingID: listingID, Quantity: qty, AvgBuyPrice: price,
		}).Error
	}
	totalCost := existing.AvgBuyPrice.Mul(decimal.NewFromInt(existing.Quantity)).Add(price.Mul(decimal.NewFromInt(qty)))
	newQty := existing.Quantity + qty
	newAvg := totalCost.Div(decimal.NewFromInt(newQty))
	return tx.Model(&existing).Updates(map[string]interface{}{"quantity": newQty, "avg_buy_price": newAvg}).Error
}

// Matchable returns the resting orders an incoming order can trade against,
// best price first, then oldest, locked for update. A nil limit accepts every
// price. Resting market orders (only banks have them) rank first because they
// accept any price; they are left out when the incoming order has no price
// either, since nothing would set the trade price.
func (e *Engine) Matchable(tx *gorm.DB, listingID uint64, incoming string, limit *decimal.Decimal) ([]model.OrderBookEntry, error) {
	side, better, priceOrder := "ask", "price <= ?", "price ASC"
	if incoming == "ask" {
		side, better, priceOrder = "bid", "price >= ?", "price DESC"
	}
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("listing_id = ? AND direction = ? AND status = 'active' AND order_type IN ('limit','market')", listingID, side)
	if limit == nil {
		q = q.Where("price IS NOT NULL")
	} else {
		q = q.Where("price IS NULL OR "+better, *limit)
	}
	var entries []model.OrderBookEntry
	err := q.Order("CASE WHEN price IS NULL THEN 0 ELSE 1 END, " + priceOrder + ", created_at ASC, id ASC").Find(&entries).Error
	return entries, err
}

// Fill is a quantity to take from one resting order.
type Fill struct {
	Entry    *model.OrderBookEntry
	Quantity int64
}

// PlanFills spreads quantity over the resting orders in the given order.
// Resting all-or-none orders are taken completely or skipped.
func PlanFills(resting []model.OrderBookEntry, quantity int64) (fills []Fill, filled int64) {
	for i := range resting {
		left := quantity - filled
		if left <= 0 {
			break
		}
		entry := &resting[i]
		if entry.AllOrNone && entry.RemainingQuantity > left {
			continue
		}
		take := min(left, entry.RemainingQuantity)
		fills = append(fills, Fill{Entry: entry, Quantity: take})
		filled += take
	}
	return fills, filled
}

// SettleFill applies one trade to one side of it: it reduces the order, moves
// the agent's cash and units, and records the fill on a bank's order. Orders
// belong either to an agent or to a bank; banks keep their own accounts. The
// counterparty is the order on the other side, or nil for a client without one.
// A trade that is still to be settled keeps what the agent receives locked.
func (e *Engine) SettleFill(tx *gorm.DB, entry, counterparty *model.OrderBookEntry, trade *model.Trade, settling bool) error {
	entry.RemainingQuantity -= trade.Quantity
	if entry.RemainingQuantity <= 0 {
		entry.Status = "filled"
	}
	if err := repository.SaveVersioned(tx, entry); err != nil {
		return err
	}
	if entry.BankOrderID != nil {
		return recordBankFill(tx, *entry.BankOrderID, trade)
	}
	if entry.AgentID == nil {
		return nil
	}
	if counterparty == nil || counterparty.AgentID == nil {
		if err := recordExchangeWithOutside(tx, entry.Direction, trade); err != nil {
			return err
		}
	}
	isMarket := entry.OrderType == "market"
	if entry.Direction == "ask" {
		if err := e.settleAgentSellFill(tx, *entry.AgentID, entry.ListingID, trade.Price, trade.Quantity, isMarket); err != nil || !settling {
			return err
		}
		return e.agentRepo.LockCash(tx, *entry.AgentID, value(trade))
	}
	if err := e.settleAgentBuyFill(tx, *entry.AgentID, trade.Price, trade.Quantity, isMarket, entry.Price); err != nil {
		return err
	}
	if err := e.upsertAgentHoldingInTx(tx, *entry.AgentID, entry.ListingID, trade.Quantity, trade.Price); err != nil || !settling {
		return err
	}
	return e.agentRepo.LockHolding(tx, *entry.AgentID, entry.ListingID, trade.Quantity)
}

// value returns what a trade costs.
func value(trade *model.Trade) decimal.Decimal {
	return trade.Price.Mul(decimal.NewFromInt(trade.Quantity))
}

// recordExchangeWithOutside notes what a trade between an agent and a client
// brought into the simulated market and what it took out.
func recordExchangeWithOutside(tx *gorm.DB, agentSide string, trade *model.Trade) error {
	units, cash := trade.Quantity, value(trade)
	if agentSide == "ask" {
		units = -units
	} else {
		cash = cash.Neg()
	}
	totals := repository.NewMarketTotalRepository(tx)
	if err := totals.AddUnits(trade.ListingID, units); err != nil {
		return err
	}
	return totals.AddCash(cash)
}

// recordBankFill stores a fill and moves the bank order to partial or filled.
func recordBankFill(tx *gorm.DB, bankOrderID uint64, trade *model.Trade) error {
	var order model.BankOrder
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, bankOrderID).Error; err != nil {
		return fmt.Errorf("load bank order: %w", err)
	}
	if err := tx.Create(&model.BankOrderFill{
		BankOrderID: order.ID,
		TradeID:     trade.ID,
		Price:       trade.Price,
		Quantity:    trade.Quantity,
		TotalCost:   value(trade),
		FilledAt:    trade.ExecutedAt,
	}).Error; err != nil {
		return fmt.Errorf("record bank fill: %w", err)
	}
	order.FilledQuantity += trade.Quantity
	if order.Status != "cancelled" { // else only a reserved part was left of it
		order.Status = "partial"
	}
	if order.FilledQuantity >= order.Quantity {
		order.Status = "filled"
	}
	return repository.SaveVersioned(tx, &order)
}

// matched is what a transaction has done to a listing. It is announced after the
// commit.
type matched struct {
	book        *BookChanges
	trades      []model.Trade
	settlements []model.ProtocolSettlement
}

// publish announces the changes. The caller holds the listing's lock.
func (e *Engine) publish(listingID uint64, m *matched) {
	e.PublishTrades(m.trades)
	m.book.Publish(listingID)
	e.PublishSettlements(m.settlements)
}

// SubmitOrder inserts an order into the book and immediately attempts to match
// it against opposing resting orders using price-time priority.
//
// Returns the (possibly updated) entry, any trades that were executed, and an error.
// Both agent orders (AgentID set) and bank orders (BankOrderID set) use this
// identical code path.
func (e *Engine) SubmitOrder(entry *model.OrderBookEntry) (*model.OrderBookEntry, []model.Trade, error) {
	return e.SubmitOrderWith(entry, func(*gorm.DB) error { return nil })
}

// SubmitOrderWith is SubmitOrder with a step that runs first in the same
// transaction. If either fails, nothing is stored.
func (e *Engine) SubmitOrderWith(entry *model.OrderBookEntry, first func(tx *gorm.DB) error) (*model.OrderBookEntry, []model.Trade, error) {
	mu := e.getLock(entry.ListingID)
	mu.Lock()
	defer mu.Unlock()
	m := &matched{book: e.NewBookChanges()}
	err := e.db.Transaction(func(tx *gorm.DB) error {
		if err := first(tx); err != nil {
			return err
		}
		return e.submit(tx, entry, m)
	})
	if err != nil {
		return entry, nil, err
	}
	e.publish(entry.ListingID, m)
	return entry, m.trades, nil
}

// submit stores and matches a new order. The caller holds the listing's lock.
func (e *Engine) submit(tx *gorm.DB, entry *model.OrderBookEntry, m *matched) error {
	if err := CheckLimits(entry.Quantity, entry.Price, entry.StopPrice); err != nil {
		return err
	}
	isMarketOrder := entry.OrderType == "market"
	isStopOrder := entry.OrderType == "stop" || entry.OrderType == "stop_limit"
	if isMarketOrder {
		entry.Price = nil
	} else if entry.Price != nil {
		// Lock and settle with the price as the database stores it.
		price := entry.Price.Round(priceScale)
		entry.Price = &price
	}
	if err := e.cancelOwnOpposites(tx, entry, m); err != nil {
		return err
	}

	// Agents must own what they offer. Limit orders lock it; market orders
	// fill now or not at all, so they only get a spending cap.
	var budget budget
	if entry.AgentID != nil && !isStopOrder {
		var err error
		switch {
		case isMarketOrder && entry.Direction == "bid":
			budget.cash, err = e.spendableCash(tx, *entry.AgentID)
		case isMarketOrder:
			budget.units, err = e.sellableUnits(tx, *entry.AgentID, entry.ListingID)
		case entry.Direction == "bid" && entry.Price == nil:
			err = fmt.Errorf("limit buy order requires a price")
		case entry.Direction == "bid":
			err = e.validateAndLockAgentBuy(tx, *entry.AgentID, *entry.Price, entry.Quantity)
		default:
			err = e.validateAndLockAgentSell(tx, *entry.AgentID, entry.ListingID, entry.Quantity)
		}
		if err != nil {
			return err
		}
	}

	if err := tx.Create(entry).Error; err != nil {
		return err
	}
	if isStopOrder {
		return nil // waits outside the book until CheckAndTriggerStops fires it
	}
	if err := e.match(tx, entry, budget, m); err != nil {
		return err
	}
	if entry.AgentID != nil && isMarketOrder && entry.RemainingQuantity > 0 {
		// Nothing is locked behind the remainder, so it must not rest.
		entry.Status = "cancelled"
		if err := repository.SaveVersioned(tx, entry); err != nil {
			return err
		}
	}
	m.book.After(entry)
	return nil
}

// Return matches orders that come back into the book, because a reservation or a
// trade of theirs has ended. Others may have passed them in the meantime. The
// caller holds the listing's lock, has saved the orders as active and noted that
// in the book changes, and calls the returned function after the commit.
func (e *Engine) Return(tx *gorm.DB, listingID uint64, entryIDs []uint64, book *BookChanges) (publish func(), err error) {
	m := &matched{book: book}
	for _, id := range entryIDs {
		var entry model.OrderBookEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&entry, id).Error; err != nil {
			return nil, err
		}
		if entry.Status != "active" {
			continue // filled by one that came back before it
		}
		if err := e.cancelOwnOpposites(tx, &entry, m); err != nil {
			return nil, err
		}
		book.Before(&entry)
		if err := e.match(tx, &entry, budget{}, m); err != nil {
			return nil, err
		}
		book.After(&entry)
	}
	return func() { e.publish(listingID, m) }, nil
}

// cancelOwnOpposites cancels the orders of an agent that its limit order would
// meet. An agent never trades with itself, because that would only fake volume,
// and both orders in the book would make the best bid higher than the best ask.
func (e *Engine) cancelOwnOpposites(tx *gorm.DB, entry *model.OrderBookEntry, m *matched) error {
	if entry.AgentID == nil || entry.OrderType != "limit" || entry.Price == nil {
		return nil
	}
	opposites, err := e.Matchable(tx.Where("agent_id = ?", *entry.AgentID), entry.ListingID, entry.Direction, entry.Price)
	if err != nil {
		return err
	}
	for i := range opposites {
		if err := e.cancel(tx, &opposites[i], m.book); err != nil {
			return err
		}
	}
	return nil
}

// budget is what an agent can spend with a market order.
type budget struct {
	cash  decimal.Decimal
	units int64
}

// match trades an active order against the orders in the book.
func (e *Engine) match(tx *gorm.DB, entry *model.OrderBookEntry, budget budget, m *matched) error {
	opposites, err := e.Matchable(tx, entry.ListingID, entry.Direction, entry.Price)
	if err != nil {
		return err
	}
	if entry.AgentID != nil { // a market order passes over the agent's own orders
		opposites = slices.DeleteFunc(opposites, func(o model.OrderBookEntry) bool { return o.AgentID != nil && *o.AgentID == *entry.AgentID })
	}
	fills, fillable := PlanFills(opposites, entry.RemainingQuantity)
	if entry.AllOrNone && fillable < entry.RemainingQuantity {
		return nil // cannot fill completely: waits
	}

	// The fills of an all-or-none order stand or fall together.
	var legs []Leg
	groupSettles := entry.AllOrNone && slices.ContainsFunc(fills, func(f Fill) bool { return e.Settles(f.Entry) })

	for _, f := range fills {
		// Price-time priority: the resting order sets the price. A resting
		// market order has none, so it trades at the incoming limit.
		price := entry.Price
		if f.Entry.Price != nil {
			price = f.Entry.Price
		}

		qty := f.Quantity
		if entry.AgentID != nil && entry.OrderType == "market" {
			if entry.Direction == "bid" {
				qty = min(qty, budget.cash.Div(*price).IntPart())
				budget.cash = budget.cash.Sub(price.Mul(decimal.NewFromInt(qty)))
			} else {
				qty = min(qty, budget.units)
				budget.units -= qty
			}
			if qty <= 0 || (f.Entry.AllOrNone && qty < f.Entry.RemainingQuantity) {
				break
			}
		}

		trade := model.Trade{ListingID: entry.ListingID, Price: *price, Quantity: qty, ExecutedAt: time.Now()}
		if entry.Direction == "bid" {
			trade.BuyEntryID, trade.SellEntryID = entry.ID, f.Entry.ID
		} else {
			trade.BuyEntryID, trade.SellEntryID = f.Entry.ID, entry.ID
		}
		if err := tx.Create(&trade).Error; err != nil {
			return err
		}
		settling := e.Settles(entry) || e.Settles(f.Entry) || groupSettles
		if err := e.SettleFill(tx, entry, f.Entry, &trade, settling); err != nil {
			return err
		}
		m.book.Before(f.Entry)
		if err := e.SettleFill(tx, f.Entry, entry, &trade, settling); err != nil {
			return err
		}
		m.book.After(f.Entry)
		m.trades = append(m.trades, trade)
		if settling {
			legs = append(legs, Leg{Trade: trade, Entries: []*model.OrderBookEntry{entry, f.Entry}})
		}
	}
	for len(legs) > 0 {
		together := 1
		if entry.AllOrNone {
			together = len(legs)
		}
		opened, err := e.OpenSettlements(tx, 0, legs[:together])
		if err != nil {
			return err
		}
		m.settlements, legs = append(m.settlements, opened...), legs[together:]
	}
	return nil
}

func (e *Engine) spendableCash(tx *gorm.DB, agentID uint64) (decimal.Decimal, error) {
	agent, err := e.agentRepo.GetAgentForUpdate(tx, agentID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("load agent: %w", err)
	}
	if !agent.AvailableCash().IsPositive() {
		return decimal.Zero, fmt.Errorf("%w: no available cash for market buy", ErrCannotAfford)
	}
	return agent.AvailableCash(), nil
}

func (e *Engine) sellableUnits(tx *gorm.DB, agentID, listingID uint64) (int64, error) {
	units, err := e.availableUnits(tx, agentID, listingID)
	if err == nil && units <= 0 {
		err = fmt.Errorf("%w: no available holdings for market sell", ErrCannotAfford)
	}
	return units, err
}

// availableUnits returns how many units of a listing an agent has that are not
// locked.
func (e *Engine) availableUnits(tx *gorm.DB, agentID, listingID uint64) (int64, error) {
	holding, err := e.agentRepo.GetHoldingForUpdate(tx, agentID, listingID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("load holding: %w", err)
	}
	return holding.AvailableQuantity(), nil
}

// MiddlePrice returns the price of a listing: the middle between its best prices
// or, if one side of the book is empty, the price of its last trade. A listing
// that was never traded keeps the price it has.
func MiddlePrice(l *model.Listing, bid, ask decimal.Decimal) decimal.Decimal {
	switch {
	case bid.IsPositive() && ask.IsPositive():
		return bid.Add(ask).DivRound(decimal.NewFromInt(2), priceScale)
	case l.LastTradePrice.IsPositive():
		return l.LastTradePrice
	default:
		return l.Price
	}
}

// MarketPrice returns the MiddlePrice of a listing as the book is now.
func (e *Engine) MarketPrice(listingID uint64) (decimal.Decimal, error) {
	listing, err := e.listingRepo.GetByID(listingID)
	if err != nil {
		return decimal.Zero, err
	}
	return e.priceOf(listing)
}

func (e *Engine) priceOf(listing *model.Listing) (decimal.Decimal, error) {
	var bid, ask decimal.Decimal
	for side, price := range map[string]*decimal.Decimal{"bid": &bid, "ask": &ask} {
		best, err := e.obRepo.Best(listing.ID, side)
		if err != nil {
			return decimal.Zero, err
		}
		if best != nil {
			*price = *best
		}
	}
	return MiddlePrice(listing, bid, ask), nil
}

// UpdateListingPrice adds a trade to the figures of the trading day and sets the
// price that results from the book after it.
func (e *Engine) UpdateListingPrice(listingID uint64, tradePrice decimal.Decimal, tradeVolume int64) error {
	// The listing's lock keeps other trades away, but the end of the trading day
	// changes all listings at once. Losing to it once is possible, not repeatedly.
	var err error
	for range 3 {
		var listing *model.Listing
		if listing, err = e.listingRepo.GetByID(listingID); err != nil {
			return err
		}
		if listing.PreviousClose.IsZero() { // never traded before
			listing.PreviousClose = listing.Price
		}
		if listing.Open.IsZero() {
			listing.Open = tradePrice
		}
		listing.LastTradePrice = tradePrice
		if listing.Price, err = e.priceOf(listing); err != nil {
			return err
		}
		listing.High = decimal.Max(listing.High, tradePrice, listing.Price)
		if low := decimal.Min(tradePrice, listing.Price); listing.Low.IsZero() || low.LessThan(listing.Low) {
			listing.Low = low
		}
		listing.Change = listing.Price.Sub(listing.PreviousClose)
		listing.Volume += tradeVolume
		listing.LastRefresh = time.Now()
		if err = e.listingRepo.Save(listing); err == nil && listing.SecurityType == "option" {
			return e.addOpenInterest(e.db, listing.SecurityID, tradeVolume)
		}
		if !errors.Is(err, repository.ErrStaleRecord) {
			return err
		}
	}
	return err
}

// addOpenInterest counts the contracts of an option that were bought.
func (e *Engine) addOpenInterest(tx *gorm.DB, optionID uint64, contracts int64) error {
	return tx.Model(&model.Option{}).Where("id = ?", optionID).
		UpdateColumn("open_interest", gorm.Expr("open_interest + ?", contracts)).Error
}

// UnlockAgentOrder releases the cash or units locked behind the open part of an
// agent's limit order. Market and stop orders lock nothing.
func (e *Engine) UnlockAgentOrder(tx *gorm.DB, entry *model.OrderBookEntry) error {
	if entry.AgentID == nil || entry.RemainingQuantity <= 0 || entry.OrderType != "limit" {
		return nil
	}
	if entry.Direction == "bid" {
		return e.agentRepo.UnlockCash(tx, *entry.AgentID, entry.Price.Mul(decimal.NewFromInt(entry.RemainingQuantity)))
	}
	return e.agentRepo.UnlockHolding(tx, *entry.AgentID, entry.ListingID, entry.RemainingQuantity)
}

// CancelStaleAgentOrder cancels an agent order and releases its locks. It
// re-reads the order under the listing's lock, so an order that was filled in
// the meantime is left alone. It reports whether the order was cancelled.
func (e *Engine) CancelStaleAgentOrder(listingID, entryID uint64) (cancelled bool, err error) {
	mu := e.getLock(listingID)
	mu.Lock()
	defer mu.Unlock()
	book := e.NewBookChanges()
	err = e.db.Transaction(func(tx *gorm.DB) error {
		var entry model.OrderBookEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&entry, entryID).Error; err != nil {
			return err
		}
		if entry.Status != "active" {
			return nil
		}
		cancelled = true
		return e.cancel(tx, &entry, book)
	})
	if err != nil {
		return false, err
	}
	book.Publish(listingID)
	return cancelled, nil
}

// cancel takes an active order out of the book and releases what is locked
// behind it.
func (e *Engine) cancel(tx *gorm.DB, entry *model.OrderBookEntry, book *BookChanges) error {
	if err := e.UnlockAgentOrder(tx, entry); err != nil {
		return err
	}
	book.Before(entry)
	entry.Status = "cancelled"
	return repository.SaveVersioned(tx, entry)
}
