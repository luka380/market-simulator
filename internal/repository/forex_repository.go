package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ForexRepository struct {
	db *gorm.DB
}

func NewForexRepository(db *gorm.DB) *ForexRepository {
	return &ForexRepository{db: db}
}

func (r *ForexRepository) Upsert(pair *model.ForexPair) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ticker"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "base_currency", "quote_currency", "liquidity", "exchange_id"}),
	}).Create(pair).Error
}

func (r *ForexRepository) FindByTicker(ticker string) (*model.ForexPair, error) {
	var pair model.ForexPair
	err := r.db.Where("ticker = ?", ticker).First(&pair).Error
	return &pair, err
}

func (r *ForexRepository) ListAll() ([]model.ForexPair, error) {
	var pairs []model.ForexPair
	err := r.db.Find(&pairs).Error
	return pairs, err
}

func (r *ForexRepository) GetByID(id uint64) (*model.ForexPair, error) {
	var pair model.ForexPair
	err := r.db.First(&pair, id).Error
	return &pair, err
}
