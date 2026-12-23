package repository

import (
	"strings"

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
	err := r.db.Where("ticker IN ?", []string{ticker, PairTicker(ticker)}).First(&pair).Error
	return &pair, err
}

// PairTicker spells the ticker of a currency pair with a slash. Clients can leave
// it out: "EURUSD" is "EUR/USD".
func PairTicker(ticker string) string {
	if len(ticker) == 6 {
		ticker = ticker[:3] + "/" + ticker[3:]
	}
	return strings.ToUpper(ticker)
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
