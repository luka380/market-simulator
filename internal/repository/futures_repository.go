package repository

import (
	"time"

	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FuturesRepository struct {
	db *gorm.DB
}

func NewFuturesRepository(db *gorm.DB) *FuturesRepository {
	return &FuturesRepository{db: db}
}

func (r *FuturesRepository) Upsert(contract *model.FuturesContract) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ticker"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "contract_size", "contract_unit", "settlement_date", "exchange_id"}),
	}).Create(contract).Error
}

func (r *FuturesRepository) FindByTicker(ticker string) (*model.FuturesContract, error) {
	var fc model.FuturesContract
	err := r.db.Where("ticker = ?", ticker).First(&fc).Error
	return &fc, err
}

func (r *FuturesRepository) ListAll() ([]model.FuturesContract, error) {
	var contracts []model.FuturesContract
	err := r.db.Order("id").Find(&contracts).Error
	return contracts, err
}

func (r *FuturesRepository) Count() (int64, error) {
	var count int64
	err := r.db.Model(&model.FuturesContract{}).Count(&count).Error
	return count, err
}

// FuturesFilters limits a list of contracts. Zero values mean no limit.
type FuturesFilters struct {
	ExchangeID       uint64
	SettlementBefore time.Time
}

// ListPaginated returns one page of the contracts that can be traded, and their
// total number.
func (r *FuturesRepository) ListPaginated(page, perPage int, filters FuturesFilters) ([]model.FuturesContract, int64, error) {
	contracts := []model.FuturesContract{}
	var total int64
	q := r.db.Model(&model.FuturesContract{}).Where("id NOT IN (?)", expiredIDs(r.db, "futures"))
	if filters.ExchangeID != 0 {
		q = q.Where("exchange_id = ?", filters.ExchangeID)
	}
	if !filters.SettlementBefore.IsZero() {
		q = q.Where("settlement_date < ?", filters.SettlementBefore)
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := q.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&contracts).Error
	return contracts, total, err
}
