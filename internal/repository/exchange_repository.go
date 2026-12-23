package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ExchangeRepository struct {
	db *gorm.DB
}

func NewExchangeRepository(db *gorm.DB) *ExchangeRepository {
	return &ExchangeRepository{db: db}
}

func (r *ExchangeRepository) Upsert(exchange *model.StockExchange) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "mic_code"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "acronym", "polity", "currency", "time_zone", "open_time", "close_time", "pre_market_open", "post_market_close"}),
	}).Create(exchange).Error
}

func (r *ExchangeRepository) FindByMIC(mic string) (*model.StockExchange, error) {
	var exchange model.StockExchange
	err := r.db.Where("mic_code = ?", mic).First(&exchange).Error
	return &exchange, err
}

// ExchangeFilters limits a list of exchanges. Empty values mean no limit.
type ExchangeFilters struct {
	Currency string
	Polity   string
	Search   string // part of the name, acronym or MIC
}

func (r *ExchangeRepository) List(filters ExchangeFilters) ([]model.StockExchange, error) {
	exchanges := []model.StockExchange{}
	q := r.db.Order("id")
	if filters.Currency != "" {
		q = q.Where("currency = ?", filters.Currency)
	}
	if filters.Polity != "" {
		q = q.Where("polity = ?", filters.Polity)
	}
	if filters.Search != "" {
		q = search(q, filters.Search, "name", "acronym", "mic_code")
	}
	return exchanges, q.Find(&exchanges).Error
}

func (r *ExchangeRepository) ListAll() ([]model.StockExchange, error) {
	var exchanges []model.StockExchange
	err := r.db.Order("id").Find(&exchanges).Error
	return exchanges, err
}

func (r *ExchangeRepository) GetByID(id uint64) (*model.StockExchange, error) {
	var exchange model.StockExchange
	err := r.db.First(&exchange, id).Error
	return &exchange, err
}
