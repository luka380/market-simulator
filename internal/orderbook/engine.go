package orderbook

import (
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
	tradeRepo   *repository.TradeRepository
	listingRepo *repository.ListingRepository
	locks       sync.Map // map[uint64]*sync.Mutex — per-listing locks
}

// NewEngine creates a new matching engine.
func NewEngine(db *gorm.DB, obRepo *repository.OrderBookRepository, tradeRepo *repository.TradeRepository, listingRepo *repository.ListingRepository) *Engine {
	return &Engine{db: db, obRepo: obRepo, tradeRepo: tradeRepo, listingRepo: listingRepo}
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

// SubmitOrder inserts an order into the book and immediately attempts to match
// it against opposing resting orders using price-time priority.
//
// Returns the (possibly updated) entry, any trades that were executed, and an error.
// Both agent orders (AgentID set) and bank orders (BankOrderID set) use this
// identical code path.
func (e *Engine) SubmitOrder(entry *model.OrderBookEntry) (*model.OrderBookEntry, []model.Trade, error) {
	mu := e.getLock(entry.ListingID)
	mu.Lock()
	defer mu.Unlock()

	var trades []model.Trade
	err := e.db.Transaction(func(tx *gorm.DB) error {
		// 1. Save the incoming order
		if err := tx.Create(entry).Error; err != nil {
			return err
		}

		// 2. Stop/stop_limit orders just sit on the book until triggered
		if entry.OrderType == "stop" || entry.OrderType == "stop_limit" {
			return nil
		}

		// 3. Find opposing matchable entries with SELECT FOR UPDATE
		var opposites []model.OrderBookEntry
		if entry.Direction == "bid" {
			// Buy: match against asks where ask.price <= our price (or market order matches all)
			if entry.OrderType == "market" || entry.Price == nil {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", entry.ListingID).
					Order("price ASC, created_at ASC").
					Find(&opposites)
			} else {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL AND price <= ?", entry.ListingID, *entry.Price).
					Order("price ASC, created_at ASC").
					Find(&opposites)
			}
		} else { // ask
			// Sell: match against bids where bid.price >= our price (or market order matches all)
			if entry.OrderType == "market" || entry.Price == nil {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", entry.ListingID).
					Order("price DESC, created_at ASC").
					Find(&opposites)
			} else {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL AND price >= ?", entry.ListingID, *entry.Price).
					Order("price DESC, created_at ASC").
					Find(&opposites)
			}
		}

		// 4. All-or-none check: if we can't fill the full quantity, leave it resting
		if entry.AllOrNone {
			totalAvailable := int64(0)
			for _, o := range opposites {
				totalAvailable += o.RemainingQuantity
			}
			if totalAvailable < entry.RemainingQuantity {
				return nil // can't fill fully, rests on book
			}
		}

		// 5. Match loop — price-time priority
		for i := range opposites {
			if entry.RemainingQuantity <= 0 {
				break
			}
			opp := &opposites[i]

			// Skip if opposing is also all-or-none and we can't fill it fully
			if opp.AllOrNone && opp.RemainingQuantity > entry.RemainingQuantity {
				continue
			}

			matchQty := entry.RemainingQuantity
			if opp.RemainingQuantity < matchQty {
				matchQty = opp.RemainingQuantity
			}

			// Execution price = the RESTING order's price (price-time priority rule)
			execPrice := *opp.Price

			trade := model.Trade{
				ListingID:  entry.ListingID,
				Price:      execPrice,
				Quantity:   matchQty,
				ExecutedAt: time.Now(),
			}
			if entry.Direction == "bid" {
				trade.BuyEntryID = entry.ID
				trade.SellEntryID = opp.ID
			} else {
				trade.BuyEntryID = opp.ID
				trade.SellEntryID = entry.ID
			}
			if err := tx.Create(&trade).Error; err != nil {
				return err
			}
			trades = append(trades, trade)

			// Update quantities
			entry.RemainingQuantity -= matchQty
			opp.RemainingQuantity -= matchQty

			if opp.RemainingQuantity <= 0 {
				opp.Status = "filled"
			}
			if err := tx.Save(opp).Error; err != nil {
				return err
			}
		}

		if entry.RemainingQuantity <= 0 {
			entry.Status = "filled"
		}
		return tx.Save(entry).Error
	})

	return entry, trades, err
}

// MarketPrice returns (bestBid + bestAsk) / 2 for a listing.
// If one side is empty, returns the other side's best price.
// If both empty, returns zero.
func (e *Engine) MarketPrice(listingID uint64) (decimal.Decimal, error) {
	bid, err := e.obRepo.BestBid(listingID)
	if err != nil {
		return decimal.Zero, err
	}
	ask, err := e.obRepo.BestAsk(listingID)
	if err != nil {
		return decimal.Zero, err
	}
	if bid == nil && ask == nil {
		return decimal.Zero, nil
	}
	if bid == nil {
		return *ask, nil
	}
	if ask == nil {
		return *bid, nil
	}
	return bid.Add(*ask).Div(decimal.NewFromInt(2)), nil
}

// UpdateListingPrice recalculates and updates a listing's price from the
// latest trade. Called after trades execute to keep listing data current.
func (e *Engine) UpdateListingPrice(listingID uint64, tradePrice decimal.Decimal, tradeVolume int64) error {
	listing, err := e.listingRepo.GetByID(listingID)
	if err != nil {
		return err
	}

	newPrice := tradePrice
	high := listing.High
	low := listing.Low
	if newPrice.GreaterThan(high) {
		high = newPrice
	}
	if low.IsZero() || newPrice.LessThan(low) {
		low = newPrice
	}
	change := newPrice.Sub(listing.Price)
	volume := listing.Volume + tradeVolume

	return e.listingRepo.UpdatePrice(listing, newPrice, high, low, change, volume)
}
