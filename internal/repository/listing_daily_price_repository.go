package repository

import (
	"time"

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

func (r *ListingDailyPriceRepository) ListByListing(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	var prices []model.ListingDailyPrice
	err := r.db.Where("listing_id = ?", listingID).
		Order("date DESC").
		Limit(days).
		Find(&prices).Error
	return prices, err
}

func (r *ListingDailyPriceRepository) LatestDate(listingID uint64) (time.Time, error) {
	var dp model.ListingDailyPrice
	err := r.db.Where("listing_id = ?", listingID).Order("date DESC").First(&dp).Error
	return dp.Date, err
}
