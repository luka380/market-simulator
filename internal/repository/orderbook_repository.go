package repository

import (
	"slices"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
)

type OrderBookRepository struct {
	db *gorm.DB
}

func NewOrderBookRepository(db *gorm.DB) *OrderBookRepository {
	return &OrderBookRepository{db: db}
}

// PriceLevel is the quantity on offer at one price.
type PriceLevel struct {
	Price         decimal.Decimal
	TotalQuantity int64
}

// shown selects the entries that make up the public order book. An all-or-none
// order is not shown, because smaller orders cannot trade with it: its price is
// no offer to everyone.
const shown = "status = 'active' AND order_type = 'limit' AND price IS NOT NULL AND NOT all_or_none"

// visible selects one side of a listing's public order book.
const visible = "listing_id = ? AND direction = ? AND " + shown

// Levels returns one side ("bid" or "ask") of a listing's order book, best price
// first.
func (r *OrderBookRepository) Levels(listingID uint64, side string, limit int) ([]PriceLevel, error) {
	order := "price ASC"
	if side == "bid" {
		order = "price DESC"
	}
	var levels []PriceLevel
	err := r.db.Model(&model.OrderBookEntry{}).
		Select("price, SUM(remaining_quantity) AS total_quantity").
		Where(visible, listingID, side).Group("price").Order(order).Limit(limit).Find(&levels).Error
	return levels, err
}

// Book returns both sides of a listing's order book, best prices first. It is one
// query, so it cannot show one side before a trade and the other one after it.
func (r *OrderBookRepository) Book(listingID uint64, depth int) (bids, asks []PriceLevel, err error) {
	var rows []struct {
		Direction string
		PriceLevel
	}
	const side = "SELECT * FROM (SELECT direction, price, SUM(remaining_quantity) AS total_quantity FROM order_book_entries WHERE " +
		visible + " GROUP BY direction, price ORDER BY price "
	err = r.db.Raw(side+"DESC LIMIT ?) AS bids UNION ALL "+side+"ASC LIMIT ?) AS asks", listingID, "bid", depth, listingID, "ask", depth).Scan(&rows).Error
	for _, row := range rows {
		if row.Direction == "bid" {
			bids = append(bids, row.PriceLevel)
		} else {
			asks = append(asks, row.PriceLevel)
		}
	}
	slices.SortFunc(bids, func(a, b PriceLevel) int { return b.Price.Cmp(a.Price) })
	slices.SortFunc(asks, func(a, b PriceLevel) int { return a.Price.Cmp(b.Price) })
	return bids, asks, err
}

// QuantityAt returns the quantity on offer at one price.
func (r *OrderBookRepository) QuantityAt(listingID uint64, side string, price decimal.Decimal) (total int64, err error) {
	err = r.db.Model(&model.OrderBookEntry{}).Select("COALESCE(SUM(remaining_quantity), 0)").
		Where(visible+" AND price = ?", listingID, side, price).Scan(&total).Error
	return total, err
}

// GetStopOrders returns active stop/stop_limit orders for a listing
func (r *OrderBookRepository) GetStopOrders(listingID uint64) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND status = 'active' AND order_type IN ('stop', 'stop_limit')", listingID).
		Find(&entries).Error
	return entries, err
}

// Best returns the best price on one side of a listing's order book, or nil if the
// side is empty.
func (r *OrderBookRepository) Best(listingID uint64, side string) (*decimal.Decimal, error) {
	levels, err := r.Levels(listingID, side, 1)
	if err != nil || len(levels) == 0 {
		return nil, err
	}
	return &levels[0].Price, nil
}

// BestPrice holds the best resting prices of one listing; an empty side is zero.
type BestPrice struct {
	Bid, Ask decimal.Decimal
}

// BestPrices returns the best prices of every listing that has an order book, in
// one query.
func (r *OrderBookRepository) BestPrices() (map[uint64]BestPrice, error) {
	var rows []struct {
		ListingID uint64
		Direction string
		Highest   decimal.Decimal
		Lowest    decimal.Decimal
	}
	err := r.db.Model(&model.OrderBookEntry{}).
		Select("listing_id, direction, MAX(price) AS highest, MIN(price) AS lowest").
		Where(shown).
		Group("listing_id, direction").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	best := make(map[uint64]BestPrice, len(rows))
	for _, row := range rows {
		b := best[row.ListingID]
		if row.Direction == "bid" {
			b.Bid = row.Highest
		} else {
			b.Ask = row.Lowest
		}
		best[row.ListingID] = b
	}
	return best, nil
}

// ActiveByAgent returns an agent's resting orders, oldest first.
func (r *OrderBookRepository) ActiveByAgent(agentID uint64) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("agent_id = ? AND status = 'active'", agentID).Order("id").Find(&entries).Error
	return entries, err
}

// ListingsWithStops returns the listings that have stop orders waiting.
func (r *OrderBookRepository) ListingsWithStops() ([]uint64, error) {
	var ids []uint64
	err := r.db.Model(&model.OrderBookEntry{}).
		Where("status = 'active' AND order_type IN ('stop', 'stop_limit')").
		Distinct().Order("listing_id").Pluck("listing_id", &ids).Error
	return ids, err
}
