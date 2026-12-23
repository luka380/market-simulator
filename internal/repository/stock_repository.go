package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type StockFilters struct {
	Sector   string
	Exchange uint64
	Search   string // part of the ticker or name
}

type StockRepository struct {
	db *gorm.DB
}

func NewStockRepository(db *gorm.DB) *StockRepository {
	return &StockRepository{db: db}
}

func (r *StockRepository) Upsert(stock *model.Stock) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ticker"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "outstanding_shares", "dividend_yield", "sector"}),
	}).Create(stock).Error
}

func (r *StockRepository) FindByTicker(ticker string) (*model.Stock, error) {
	var stock model.Stock
	err := r.db.Where("ticker = ?", ticker).First(&stock).Error
	return &stock, err
}

func (r *StockRepository) ListAll() ([]model.Stock, error) {
	var stocks []model.Stock
	err := r.db.Order("id").Find(&stocks).Error
	return stocks, err
}

func (r *StockRepository) GetByID(id uint64) (*model.Stock, error) {
	var stock model.Stock
	err := r.db.First(&stock, id).Error
	return &stock, err
}

func (r *StockRepository) Count() (int64, error) {
	var count int64
	err := r.db.Model(&model.Stock{}).Count(&count).Error
	return count, err
}

func (r *StockRepository) ListPaginated(page, perPage int, filters StockFilters) ([]model.Stock, int64, error) {
	var stocks []model.Stock
	var total int64
	q := r.db.Model(&model.Stock{})
	if filters.Sector != "" {
		q = q.Where("sector = ?", filters.Sector)
	}
	if filters.Exchange != 0 {
		q = q.Where("id IN (SELECT security_id FROM listings WHERE security_type = 'stock' AND exchange_id = ?)", filters.Exchange)
	}
	if filters.Search != "" {
		q = search(q, filters.Search, "ticker", "name")
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := q.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&stocks).Error
	return stocks, total, err
}

// MapByID returns the stocks with the given IDs, keyed by ID.
func (r *StockRepository) MapByID(ids []uint64) (map[uint64]model.Stock, error) {
	var stocks []model.Stock
	if err := r.db.Where("id IN ?", ids).Find(&stocks).Error; err != nil {
		return nil, err
	}
	byID := make(map[uint64]model.Stock, len(stocks))
	for _, stock := range stocks {
		byID[stock.ID] = stock
	}
	return byID, nil
}
