package repository

import (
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

func (r *OrderBookRepository) Create(entry *model.OrderBookEntry) error {
	return r.db.Create(entry).Error
}

func (r *OrderBookRepository) GetByID(id uint64) (*model.OrderBookEntry, error) {
	var entry model.OrderBookEntry
	err := r.db.First(&entry, id).Error
	return &entry, err
}

// PriceLevel is the quantity on offer at one price.
type PriceLevel struct {
	Price         decimal.Decimal
	TotalQuantity int64
}

// visible selects the entries that make up the public order book.
const visible = "listing_id = ? AND direction = ? AND status = 'active' AND order_type = 'limit' AND price IS NOT NULL"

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

// BestBid returns the highest resting bid price for a listing. Stop orders that
// have not triggered yet are not part of the book.
func (r *OrderBookRepository) BestBid(listingID uint64) (*decimal.Decimal, error) {
	var entry model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type = 'limit' AND price IS NOT NULL", listingID).
		Order("price DESC").
		First(&entry).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return entry.Price, nil
}

// BestAsk returns the lowest resting ask price for a listing. Stop orders that
// have not triggered yet are not part of the book.
func (r *OrderBookRepository) BestAsk(listingID uint64) (*decimal.Decimal, error) {
	var entry model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type = 'limit' AND price IS NOT NULL", listingID).
		Order("price ASC").
		First(&entry).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return entry.Price, nil
}

// BestPrice holds the best resting prices of one listing; an empty side is zero.
type BestPrice struct {
	Bid, Ask decimal.Decimal
}

// BestPrices returns what BestBid and BestAsk return, for every listing that has
// resting orders, in one query.
func (r *OrderBookRepository) BestPrices() (map[uint64]BestPrice, error) {
	var rows []struct {
		ListingID uint64
		Direction string
		Highest   decimal.Decimal
		Lowest    decimal.Decimal
	}
	err := r.db.Model(&model.OrderBookEntry{}).
		Select("listing_id, direction, MAX(price) AS highest, MIN(price) AS lowest").
		Where("status = 'active' AND order_type = 'limit' AND price IS NOT NULL").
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
