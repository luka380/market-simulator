package repository

import (
	"time"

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

func (r *OrderBookRepository) CreateInTx(tx *gorm.DB, entry *model.OrderBookEntry) error {
	return tx.Create(entry).Error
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

// GetReservedExpired returns entries with expired reservations
func (r *OrderBookRepository) GetReservedExpired() ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("status = 'reserved' AND reserved_until < ?", time.Now()).Find(&entries).Error
	return entries, err
}
