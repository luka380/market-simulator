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

// Upsert stores a pair. One that exists keeps its exchange, where it is listed,
// and the liquidity that the market gave it.
func (r *ForexRepository) Upsert(pair *model.ForexPair) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ticker"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "base_currency", "quote_currency"}),
	}).Create(pair).Error
}

func (r *ForexRepository) FindByTicker(ticker string) (*model.ForexPair, error) {
	var pair model.ForexPair
	err := r.db.Where("ticker = ?", ticker).First(&pair).Error
	return &pair, err
}

// ForexFilters limits a list of pairs. Empty values mean no limit.
type ForexFilters struct {
	BaseCurrency string
	Liquidity    string
}

func (r *ForexRepository) List(filters ForexFilters) ([]model.ForexPair, error) {
	pairs := []model.ForexPair{}
	q := r.db.Order("id")
	if filters.BaseCurrency != "" {
		q = q.Where("base_currency = ?", filters.BaseCurrency)
	}
	if filters.Liquidity != "" {
		q = q.Where("liquidity = ?", filters.Liquidity)
	}
	return pairs, q.Find(&pairs).Error
}

func (r *ForexRepository) ListAll() ([]model.ForexPair, error) {
	var pairs []model.ForexPair
	err := r.db.Order("id").Find(&pairs).Error
	return pairs, err
}
