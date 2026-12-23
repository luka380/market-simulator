package contracts

import (
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/pricing"
	"github.com/market-simulator/internal/repository"
)

// errReserved means that a client holds a reservation on the contract or has not
// settled a trade yet. That ends within minutes, and the contract expires then.
var errReserved = errors.New("orders are reserved or trades not settled")

// Expirer removes contracts from the market when they reach their settlement
// date. In their place it lists new ones, and the units that agents hold move
// over to these. Nobody owes a payout, because the simulator knows no seller of
// a contract who could pay it: cash and units in the market stay the same.
type Expirer struct {
	db     *gorm.DB
	engine *orderbook.Engine
}

func NewExpirer(db *gorm.DB, engine *orderbook.Engine) *Expirer {
	return &Expirer{db: db, engine: engine}
}

// ExpireDue replaces all contracts whose settlement date has begun and returns
// their old listings. What fails is tried again at the next call.
func (e *Expirer) ExpireDue(now time.Time) ([]uint64, error) {
	now = now.UTC()
	var expired []uint64
	var problems []error

	var futures []model.FuturesContract
	if err := e.db.Where("settlement_date <= ? AND id IN (?)", now, e.listed("futures")).Order("id").Find(&futures).Error; err != nil {
		return nil, err
	}
	for i := range futures {
		ids, err := e.replaceFuture(&futures[i], now)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", futures[i].Ticker, err))
		}
		expired = append(expired, ids...)
	}

	// All options on one stock with the same date are replaced together.
	var series []struct {
		StockID        uint64
		SettlementDate time.Time
	}
	if err := e.db.Model(&model.Option{}).Select("stock_id, settlement_date").Distinct().
		Where("settlement_date <= ? AND id IN (?)", now, e.listed("option")).
		Order("settlement_date, stock_id").Find(&series).Error; err != nil {
		return expired, err
	}
	for _, s := range series {
		ids, err := e.replaceSeries(s.StockID, s.SettlementDate, now)
		if err != nil {
			problems = append(problems, fmt.Errorf("options on stock %d: %w", s.StockID, err))
		}
		expired = append(expired, ids...)
	}
	if len(expired) > 0 {
		log.Printf("%d contracts expired and were replaced", len(expired))
	}
	return expired, errors.Join(problems...)
}

// listed selects the securities of a type that can be traded.
func (e *Expirer) listed(securityType string) *gorm.DB {
	return e.db.Model(&model.Listing{}).Select("security_id").Where("security_type = ? AND expired_at IS NULL", securityType)
}

func (e *Expirer) replaceFuture(old *model.FuturesContract, now time.Time) ([]uint64, error) {
	next := nextFuture(old, now)
	return e.replace("futures", []uint64{old.ID}, now, func(tx *gorm.DB, old model.Listing) (map[uint64]successor, error) {
		// On its last day the old contract cost as much as the commodity.
		price := pricing.FuturePrice(next.Ticker, old.Price.InexactFloat64(), pricing.Years(now, next.SettlementDate))
		err := tx.Create(&next).Error
		return map[uint64]successor{old.SecurityID: {next.ID, decimal.NewFromFloat(price).Round(8)}}, err
	})
}

func (e *Expirer) replaceSeries(stockID uint64, settlement, now time.Time) ([]uint64, error) {
	var stock model.Stock
	if err := e.db.First(&stock, stockID).Error; err != nil {
		return nil, err
	}
	var old []model.Option
	if err := e.db.Where("stock_id = ? AND settlement_date = ? AND id IN (?)", stockID, settlement, e.listed("option")).
		Order("strike_price, option_type").Find(&old).Error; err != nil {
		return nil, err
	}
	var inUse []time.Time
	if err := e.db.Model(&model.Option{}).Distinct().
		Where("stock_id = ? AND settlement_date > ?", stockID, now).Pluck("settlement_date", &inUse).Error; err != nil {
		return nil, err
	}
	ids := make([]uint64, len(old))
	for i := range old {
		ids[i] = old[i].ID
	}

	return e.replace("option", ids, now, func(tx *gorm.DB, oldListing model.Listing) (map[uint64]successor, error) {
		// The stock's price on the exchange of the options, or on any other.
		var stockListing model.Listing
		if err := tx.Where("security_type = 'stock' AND security_id = ?", stockID).
			Order(clause.Expr{SQL: "CASE WHEN exchange_id = ? THEN 0 ELSE 1 END, id", Vars: []any{oldListing.ExchangeID}}).
			First(&stockListing).Error; err != nil {
			return nil, fmt.Errorf("stock listing: %w", err)
		}
		series := NewSeries(&stock, stockListing.Price.InexactFloat64(), nextSettlement(now, inUse), now)
		// Both are sorted by strike and kind, so a holder of the third lowest call
		// gets the third lowest call again. A series that has got more strikes over
		// time shares the new ones out evenly.
		next := make([]int, len(old))
		for i := range old {
			next[i] = i%2 + 2*spread(i/2, len(old)/2, len(series)/2)
			series[next[i]].OpenInterest += old[i].OpenInterest
		}
		if err := tx.Create(&series).Error; err != nil {
			return nil, err
		}
		successors := make(map[uint64]successor, len(old))
		for i := range old {
			option := series[next[i]]
			successors[ids[i]] = successor{option.ID, option.Premium}
		}
		return successors, tx.Model(&model.Option{}).Where("id IN ?", ids).UpdateColumn("open_interest", 0).Error
	})
}

// spread maps position i of a list with from entries to one with to entries, so
// that the first and the last positions correspond.
func spread(i, from, to int) int {
	if from <= 1 {
		return 0
	}
	return (2*i*(to-1) + from - 1) / (2 * (from - 1))
}

// successor is the contract that takes the place of another one.
type successor struct {
	id    uint64
	price decimal.Decimal
}

// replace ends the listings of some contracts and lists their successors on the
// same exchanges. The callback receives one of the old listings, creates the new
// contracts and returns them by the ID of the old ones. All of it happens in one
// transaction, so a series is never left half replaced.
func (e *Expirer) replace(securityType string, securityIDs []uint64, now time.Time, create func(*gorm.DB, model.Listing) (map[uint64]successor, error)) ([]uint64, error) {
	var ids []uint64
	if err := e.db.Model(&model.Listing{}).
		Where("security_type = ? AND security_id IN ? AND expired_at IS NULL", securityType, securityIDs).
		Order("id").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	// Everyone else locks one listing at a time, so this cannot deadlock.
	books := make(map[uint64]*orderbook.BookChanges, len(ids))
	for _, id := range ids {
		mu := e.engine.GetLock(id)
		mu.Lock()
		defer mu.Unlock()
		books[id] = e.engine.NewBookChanges()
	}

	var cancelled []model.BankOrder
	err := e.db.Transaction(func(tx *gorm.DB) error {
		var old []model.Listing
		if err := tx.Where("id IN ?", ids).Order("id").Find(&old).Error; err != nil {
			return err
		}
		var err error
		if cancelled, err = e.cancelOrders(tx, ids, books); err != nil {
			return err
		}

		successors, err := create(tx, old[0])
		if err != nil {
			return err
		}
		type place struct{ security, exchange uint64 }
		created := make(map[place]uint64) // new listings; several old ones can lead to one
		for _, l := range old {
			next := successors[l.SecurityID]
			at := place{next.id, l.ExchangeID}
			if created[at] == 0 {
				listing := newListing(securityType, next, l.ExchangeID)
				if err := tx.Create(&listing).Error; err != nil {
					return err
				}
				created[at] = listing.ID
			}
			if err := moveHoldings(tx, l.ID, created[at], next.price); err != nil {
				return err
			}
		}
		return tx.Model(&model.Listing{}).Where("id IN ?", ids).
			UpdateColumns(map[string]any{"expired_at": now, "version": gorm.Expr("version + 1")}).Error
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		books[id].Publish(id)
	}
	for _, order := range cancelled {
		e.engine.PublishOrderStatus(order)
	}
	return ids, nil
}

func newListing(securityType string, security successor, exchangeID uint64) model.Listing {
	return model.Listing{
		SecurityType: securityType, SecurityID: security.id, ExchangeID: exchangeID, LastRefresh: time.Now(),
		Price: security.price, Open: security.price, High: security.price, Low: security.price, PreviousClose: security.price,
	}
}

// moveHoldings turns all units of one listing into units of another.
func moveHoldings(tx *gorm.DB, from, to uint64, price decimal.Decimal) error {
	var holdings []model.SimAgentHolding
	if err := tx.Where("listing_id = ?", from).Order("id").Find(&holdings).Error; err != nil {
		return err
	}
	for _, h := range holdings {
		// An agent can hold units of the new listing already, if several old
		// contracts were replaced by it.
		merged := tx.Model(&model.SimAgentHolding{}).Where("agent_id = ? AND listing_id = ?", h.AgentID, to).
			UpdateColumn("quantity", gorm.Expr("quantity + ?", h.Quantity))
		if merged.Error != nil {
			return merged.Error
		}
		var err error
		if merged.RowsAffected > 0 {
			err = tx.Delete(&h).Error
		} else {
			err = tx.Model(&h).UpdateColumns(map[string]any{"listing_id": to, "avg_buy_price": price}).Error
		}
		if err != nil {
			return err
		}
	}
	var total model.MarketTotal
	if err := tx.Where("listing_id = ?", from).Limit(1).Find(&total).Error; err != nil || total.ListingID == 0 {
		return err
	}
	if err := tx.Delete(&total).Error; err != nil {
		return err
	}
	return repository.NewMarketTotalRepository(tx).AddUnits(to, total.Units)
}

// cancelOrders takes every order out of the books of the listings and releases
// the cash and units behind them. It returns the orders that belong to banks.
func (e *Expirer) cancelOrders(tx *gorm.DB, listingIDs []uint64, books map[uint64]*orderbook.BookChanges) ([]model.BankOrder, error) {
	unsettled, err := repository.NewProtocolSettlementRepository(tx).AnyOpen(listingIDs)
	if err != nil {
		return nil, err
	}
	if unsettled {
		return nil, errReserved
	}
	var entries []model.OrderBookEntry
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("listing_id IN ? AND status IN ('active','reserved')", listingIDs).Order("id").Find(&entries).Error; err != nil {
		return nil, err
	}
	var cancelled []model.BankOrder
	for i := range entries {
		entry := &entries[i]
		if entry.Status == "reserved" {
			return nil, errReserved
		}
		if err := e.engine.UnlockAgentOrder(tx, entry); err != nil {
			return nil, err
		}
		books[entry.ListingID].Before(entry)
		entry.Status = "cancelled"
		if err := repository.SaveVersioned(tx, entry); err != nil {
			return nil, err
		}
		if entry.BankOrderID == nil {
			continue
		}
		var order model.BankOrder
		if err := tx.First(&order, *entry.BankOrderID).Error; err != nil {
			return nil, err
		}
		order.Status = "cancelled"
		if err := repository.SaveVersioned(tx, &order); err != nil {
			return nil, err
		}
		cancelled = append(cancelled, order)
	}
	return cancelled, nil
}
