package repository

import (
	"time"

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

// OptionFilters limits a list of options. Zero values mean no limit.
type OptionFilters struct {
	StockID        uint64
	StockTicker    string
	OptionType     string // CALL or PUT
	SettlementDate time.Time
}

// ListPaginated returns one page of the options that can be traded, and their
// total number.
func (r *OptionRepository) ListPaginated(page, perPage int, filters OptionFilters) ([]model.Option, int64, error) {
	options := []model.Option{}
	var total int64
	q := r.db.Model(&model.Option{}).Where("id NOT IN (?)", expiredIDs(r.db, "option"))
	if filters.StockID != 0 {
		q = q.Where("stock_id = ?", filters.StockID)
	}
	if filters.StockTicker != "" {
		q = q.Where("stock_id IN (?)", r.db.Model(&model.Stock{}).Select("id").Where("ticker = ?", filters.StockTicker))
	}
	if filters.OptionType != "" {
		q = q.Where("option_type = ?", filters.OptionType)
	}
	if day := filters.SettlementDate; !day.IsZero() {
		q = q.Where("settlement_date >= ? AND settlement_date < ?", day, day.AddDate(0, 0, 1))
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := q.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&options).Error
	return options, total, err
}
