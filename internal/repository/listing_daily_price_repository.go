package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ListingDailyPriceRepository struct {
	db *gorm.DB
}

func NewListingDailyPriceRepository(db *gorm.DB) *ListingDailyPriceRepository {
	return &ListingDailyPriceRepository{db: db}
}

// CreateMissing stores daily prices and skips days that are already recorded.
// It returns how many were new.
func (r *ListingDailyPriceRepository) CreateMissing(prices []model.ListingDailyPrice) (int64, error) {
	if len(prices) == 0 {
		return 0, nil
	}
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(prices, 1000)
	return result.RowsAffected, result.Error
}
