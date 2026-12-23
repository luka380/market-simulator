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
	err := r.db.Order("id").Find(&options).Error
	return options, err
}

// ListPaginated returns one page of options and the total number, for one
// underlying stock unless stockID is zero.
func (r *OptionRepository) ListPaginated(page, perPage int, stockID uint64) ([]model.Option, int64, error) {
	options := []model.Option{}
	var total int64
	q := r.db.Model(&model.Option{})
	if stockID != 0 {
		q = q.Where("stock_id = ?", stockID)
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := q.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&options).Error
	return options, total, err
}
