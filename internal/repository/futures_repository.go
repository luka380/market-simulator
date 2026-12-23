package repository

import (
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

// ListPaginated returns one page of contracts and the total number.
func (r *FuturesRepository) ListPaginated(page, perPage int) ([]model.FuturesContract, int64, error) {
	contracts := []model.FuturesContract{}
	total, err := r.Count()
	if err != nil {
		return nil, 0, err
	}
	err = r.db.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&contracts).Error
	return contracts, total, err
}
