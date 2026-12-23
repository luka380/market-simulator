package repository

import (
	"crypto/subtle"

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

// FindByAPIKey returns the bank that owns the key.
func (r *BankRepository) FindByAPIKey(key string) (*model.Bank, error) {
	hash := model.HashAPIKey(key)
	var bank model.Bank
	if err := r.db.Where("api_key_hash = ?", hash).First(&bank).Error; err != nil {
		return nil, err
	}
	// The index lookup is not constant in time. It can only leak parts of a hash,
	// but the decision itself must not depend on how the database compares text.
	if subtle.ConstantTimeCompare([]byte(bank.APIKeyHash), []byte(hash)) != 1 {
		return nil, gorm.ErrRecordNotFound
	}
	return &bank, nil
}
