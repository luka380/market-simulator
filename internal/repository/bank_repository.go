package repository

import (
	"crypto/subtle"
	"fmt"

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

func (r *BankRepository) GetByID(id uint64) (*model.Bank, error) {
	var bank model.Bank
	err := r.db.First(&bank, id).Error
	return &bank, err
}

// HashStoredAPIKeys converts a database in which banks still have their keys in
// plain text. The keys keep working. It runs in one transaction and does nothing
// when there is no such column, so it is safe on every start. Call it before
// AutoMigrate, which cannot add the required hash column to existing rows.
func HashStoredAPIKeys(db *gorm.DB) error {
	if !db.Migrator().HasTable("banks") || !db.Migrator().HasColumn("banks", "api_key") {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var banks []struct {
			ID     uint64
			APIKey string
		}
		if err := tx.Table("banks").Select("id", "api_key").Find(&banks).Error; err != nil {
			return err
		}
		if err := tx.Exec("DROP INDEX IF EXISTS idx_banks_api_key").Error; err != nil {
			return err
		}
		if err := tx.Exec("ALTER TABLE banks RENAME COLUMN api_key TO api_key_hash").Error; err != nil {
			return err
		}
		for _, bank := range banks {
			if err := tx.Table("banks").Where("id = ?", bank.ID).
				Update("api_key_hash", model.HashAPIKey(bank.APIKey)).Error; err != nil {
				return fmt.Errorf("bank %d: %w", bank.ID, err)
			}
		}
		return nil
	})
}
