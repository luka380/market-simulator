package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type TradeRepository struct {
	db *gorm.DB
}

func NewTradeRepository(db *gorm.DB) *TradeRepository {
	return &TradeRepository{db: db}
}

func (r *TradeRepository) Create(trade *model.Trade) error {
	return r.db.Create(trade).Error
}

func (r *TradeRepository) CreateInTx(tx *gorm.DB, trade *model.Trade) error {
	return tx.Create(trade).Error
}

func (r *TradeRepository) GetByID(id uint64) (*model.Trade, error) {
	var trade model.Trade
	err := r.db.First(&trade, id).Error
	return &trade, err
}

func (r *TradeRepository) ListByListing(listingID uint64, limit int) ([]model.Trade, error) {
	var trades []model.Trade
	err := r.db.Where("listing_id = ?", listingID).
		Order("executed_at DESC").
		Limit(limit).
		Find(&trades).Error
	return trades, err
}

func (r *TradeRepository) ListRecent(limit int) ([]model.Trade, error) {
	var trades []model.Trade
	err := r.db.Order("executed_at DESC").Limit(limit).Find(&trades).Error
	return trades, err
}
