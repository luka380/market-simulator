package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type BankRepository struct {
	db *gorm.DB
}

func NewBankRepository(db *gorm.DB) *BankRepository {
	return &BankRepository{db: db}
}

func (r *BankRepository) Create(bank *model.Bank) error {
	return r.db.Create(bank).Error
}

func (r *BankRepository) FindByAPIKey(key string) (*model.Bank, error) {
	var bank model.Bank
	err := r.db.Where("api_key = ?", key).First(&bank).Error
	return &bank, err
}

func (r *BankRepository) GetByID(id uint64) (*model.Bank, error) {
	var bank model.Bank
	err := r.db.First(&bank, id).Error
	return &bank, err
}

func (r *BankRepository) ListAll() ([]model.Bank, error) {
	var banks []model.Bank
	err := r.db.Find(&banks).Error
	return banks, err
}
