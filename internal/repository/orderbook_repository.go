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

// GetActiveBids returns resting limit bids sorted by price DESC (best first), then time ASC (oldest first)
func (r *OrderBookRepository) GetActiveBids(listingID uint64, limit int) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type = 'limit'", listingID).
		Order("price DESC, created_at ASC, id ASC").
		Limit(limit).
		Find(&entries).Error
	return entries, err
}

// GetActiveAsks returns resting limit asks sorted by price ASC (best first), then time ASC (oldest first)
func (r *OrderBookRepository) GetActiveAsks(listingID uint64, limit int) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type = 'limit'", listingID).
		Order("price ASC, created_at ASC, id ASC").
		Limit(limit).
		Find(&entries).Error
	return entries, err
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

// ListingsWithStops returns the listings that have stop orders waiting.
func (r *OrderBookRepository) ListingsWithStops() ([]uint64, error) {
	var ids []uint64
	err := r.db.Model(&model.OrderBookEntry{}).
		Where("status = 'active' AND order_type IN ('stop', 'stop_limit')").
		Distinct().Order("listing_id").Pluck("listing_id", &ids).Error
	return ids, err
}
