package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type OptionRepository struct {
	db *gorm.DB
}

func NewOptionRepository(db *gorm.DB) *OptionRepository {
	return &OptionRepository{db: db}
}

func (r *OptionRepository) Upsert(option *model.Option) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ticker"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "stock_id", "option_type", "strike_price", "implied_volatility", "premium", "open_interest", "settlement_date"}),
	}).Create(option).Error
}

func (r *OptionRepository) FindByTicker(ticker string) (*model.Option, error) {
	var option model.Option
	err := r.db.Where("ticker = ?", ticker).First(&option).Error
	return &option, err
}

func (r *OptionRepository) ListAll() ([]model.Option, error) {
	var options []model.Option
	err := r.db.Find(&options).Error
	return options, err
}

func (r *OptionRepository) GetByID(id uint64) (*model.Option, error) {
	var option model.Option
	err := r.db.First(&option, id).Error
	return &option, err
}

func (r *OptionRepository) ListByStockID(stockID uint64) ([]model.Option, error) {
	var options []model.Option
	err := r.db.Where("stock_id = ?", stockID).Find(&options).Error
	return options, err
}
