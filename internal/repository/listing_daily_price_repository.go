package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type ListingDailyPriceRepository struct {
	db *gorm.DB
}

func NewListingDailyPriceRepository(db *gorm.DB) *ListingDailyPriceRepository {
	return &ListingDailyPriceRepository{db: db}
}

func (r *ListingDailyPriceRepository) Create(dp *model.ListingDailyPrice) error {
	return r.db.Create(dp).Error
}
