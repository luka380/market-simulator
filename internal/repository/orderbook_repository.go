package repository

import (
	"time"

	"github.com/shopspring/decimal"
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

// GetActiveBids returns active bid orders sorted by price DESC (best first), then time ASC (oldest first)
func (r *OrderBookRepository) GetActiveBids(listingID uint64, limit int) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit', 'market')", listingID).
		Order("price DESC, created_at ASC").
		Limit(limit).
		Find(&entries).Error
	return entries, err
}

// GetActiveAsks returns active ask orders sorted by price ASC (best first), then time ASC (oldest first)
func (r *OrderBookRepository) GetActiveAsks(listingID uint64, limit int) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit', 'market')", listingID).
		Order("price ASC, created_at ASC").
		Limit(limit).
		Find(&entries).Error
	return entries, err
}

// GetMatchableAsks returns asks that can match a buy order at maxPrice, with SELECT FOR UPDATE
func (r *OrderBookRepository) GetMatchableAsks(tx *gorm.DB, listingID uint64, maxPrice decimal.Decimal) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit', 'market')", listingID)
	// For limit orders, price must be <= maxPrice. Market orders have NULL price and always match.
	q = q.Where("(price IS NOT NULL AND price <= ?) OR price IS NULL", maxPrice)
	err := q.Order("price ASC NULLS FIRST, created_at ASC").Find(&entries).Error
	return entries, err
}

// GetMatchableBids returns bids that can match a sell order at minPrice, with SELECT FOR UPDATE
func (r *OrderBookRepository) GetMatchableBids(tx *gorm.DB, listingID uint64, minPrice decimal.Decimal) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit', 'market')", listingID)
	q = q.Where("(price IS NOT NULL AND price >= ?) OR price IS NULL", minPrice)
	err := q.Order("price DESC NULLS FIRST, created_at ASC").Find(&entries).Error
	return entries, err
}

// UpdateInTx saves an order book entry within a transaction (triggers BeforeUpdate hook)
func (r *OrderBookRepository) UpdateInTx(tx *gorm.DB, entry *model.OrderBookEntry) error {
	result := tx.Save(entry)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound // optimistic lock conflict
	}
	return nil
}

// CancelByAgentOlderThan cancels old agent orders (for cleanup)
func (r *OrderBookRepository) CancelByAgentOlderThan(agentID uint64, before time.Time) error {
	return r.db.Model(&model.OrderBookEntry{}).
		Where("agent_id = ? AND status = 'active' AND created_at < ?", agentID, before).
		Update("status", "cancelled").Error
}

// GetStopOrders returns active stop/stop_limit orders for a listing
func (r *OrderBookRepository) GetStopOrders(listingID uint64) ([]model.OrderBookEntry, error) {
	var entries []model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND status = 'active' AND order_type IN ('stop', 'stop_limit')", listingID).
		Find(&entries).Error
	return entries, err
}

// BestBid returns the highest active bid price for a listing
func (r *OrderBookRepository) BestBid(listingID uint64) (*decimal.Decimal, error) {
	var entry model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND price IS NOT NULL", listingID).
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

// BestAsk returns the lowest active ask price for a listing
func (r *OrderBookRepository) BestAsk(listingID uint64) (*decimal.Decimal, error) {
	var entry model.OrderBookEntry
	err := r.db.Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND price IS NOT NULL", listingID).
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
