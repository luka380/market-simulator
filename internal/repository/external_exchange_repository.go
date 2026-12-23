package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type ExternalExchangeRepository struct {
	db *gorm.DB
}

func NewExternalExchangeRepository(db *gorm.DB) *ExternalExchangeRepository {
	return &ExternalExchangeRepository{db: db}
}

func (r *ExternalExchangeRepository) Create(e *model.ExternalExchange) error {
	return r.db.Create(e).Error
}

func (r *ExternalExchangeRepository) GetByID(id uint64) (*model.ExternalExchange, error) {
	var e model.ExternalExchange
	err := r.db.First(&e, id).Error
	return &e, err
}

func (r *ExternalExchangeRepository) ListActive() ([]model.ExternalExchange, error) {
	var exchanges []model.ExternalExchange
	err := r.db.Where("active = true").Find(&exchanges).Error
	return exchanges, err
}

func (r *ExternalExchangeRepository) ListBySource(source string) ([]model.ExternalExchange, error) {
	var exchanges []model.ExternalExchange
	err := r.db.Where("active = true AND source = ?", source).Find(&exchanges).Error
	return exchanges, err
}

func (r *ExternalExchangeRepository) FindByBankID(bankID uint64) (*model.ExternalExchange, error) {
	var e model.ExternalExchange
	err := r.db.Where("bank_id = ? AND active = true", bankID).First(&e).Error
	return &e, err
}

// Deactivate switches off an exchange. With a bank ID it touches only exchanges
// of that bank. It returns gorm.ErrRecordNotFound if there is no such exchange.
func (r *ExternalExchangeRepository) Deactivate(id uint64, bankID *uint64) error {
	q := r.db.Model(&model.ExternalExchange{}).Where("id = ?", id)
	if bankID != nil {
		q = q.Where("bank_id = ?", *bankID)
	}
	result := q.Update("active", false)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}
