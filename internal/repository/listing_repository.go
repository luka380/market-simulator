package repository

import (
	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ListingFilters struct {
	SecurityType string
	ExchangeID   uint64
}

type ListingRepository struct {
	db *gorm.DB
}

func NewListingRepository(db *gorm.DB) *ListingRepository {
	return &ListingRepository{db: db}
}

func (r *ListingRepository) Upsert(listing *model.Listing) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "security_id"}, {Name: "security_type"}, {Name: "exchange_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"price", "high", "low", "change", "volume", "last_refresh"}),
	}).Create(listing).Error
}

func (r *ListingRepository) GetByID(id uint64) (*model.Listing, error) {
	var listing model.Listing
	err := r.db.First(&listing, id).Error
	return &listing, err
}

func (r *ListingRepository) FindBySecurityAndExchange(secID uint64, secType string, exchID uint64) (*model.Listing, error) {
	var listing model.Listing
	err := r.db.Where("security_id = ? AND security_type = ? AND exchange_id = ?", secID, secType, exchID).First(&listing).Error
	return &listing, err
}

func (r *ListingRepository) ListAll() ([]model.Listing, error) {
	var listings []model.Listing
	err := r.db.Find(&listings).Error
	return listings, err
}

func (r *ListingRepository) ListPaginated(page, perPage int, filters ListingFilters) ([]model.Listing, int64, error) {
	var listings []model.Listing
	var total int64
	q := r.db.Model(&model.Listing{})
	if filters.SecurityType != "" {
		q = q.Where("security_type = ?", filters.SecurityType)
	}
	if filters.ExchangeID != 0 {
		q = q.Where("exchange_id = ?", filters.ExchangeID)
	}
	q.Count(&total)
	err := q.Offset((page - 1) * perPage).Limit(perPage).Find(&listings).Error
	return listings, total, err
}

func (r *ListingRepository) UpdatePrice(listing *model.Listing, price, high, low, change decimal.Decimal, volume int64) error {
	listing.Price = price
	listing.High = high
	listing.Low = low
	listing.Change = change
	listing.Volume = volume
	return SaveVersioned(r.db, listing)
}

func (r *ListingRepository) ListBySecurityID(securityID uint64, securityType string) ([]model.Listing, error) {
	var listings []model.Listing
	err := r.db.Where("security_id = ? AND security_type = ?", securityID, securityType).Find(&listings).Error
	return listings, err
}

func (r *ListingRepository) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	var prices []model.ListingDailyPrice
	err := r.db.Where("listing_id = ?", listingID).Order("date DESC").Limit(days).Find(&prices).Error
	return prices, err
}
