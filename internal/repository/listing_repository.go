package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ListingFilters struct {
	SecurityType string
	ExchangeID   uint64
}

// expiredIDs selects the contracts of a type that are no longer traded.
func expiredIDs(db *gorm.DB, securityType string) *gorm.DB {
	return db.Model(&model.Listing{}).Select("security_id").Where("security_type = ? AND expired_at IS NOT NULL", securityType)
}

// notExpired leaves out contracts that have reached their settlement date.
const notExpired = "expired_at IS NULL"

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

// ListAll returns every listing that can be traded.
func (r *ListingRepository) ListAll() ([]model.Listing, error) {
	var listings []model.Listing
	err := r.db.Where(notExpired).Order("id").Find(&listings).Error
	return listings, err
}

func (r *ListingRepository) ListPaginated(page, perPage int, filters ListingFilters) ([]model.Listing, int64, error) {
	var listings []model.Listing
	var total int64
	q := r.db.Model(&model.Listing{}).Where(notExpired)
	if filters.SecurityType != "" {
		q = q.Where("security_type = ?", filters.SecurityType)
	}
	if filters.ExchangeID != 0 {
		q = q.Where("exchange_id = ?", filters.ExchangeID)
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := q.Order("id").Offset((page - 1) * perPage).Limit(perPage).Find(&listings).Error
	return listings, total, err
}

// Save stores a changed listing, or returns ErrStaleRecord if another change came
// first.
func (r *ListingRepository) Save(listing *model.Listing) error {
	return SaveVersioned(r.db, listing)
}

func (r *ListingRepository) ListBySecurityID(securityID uint64, securityType string) ([]model.Listing, error) {
	var listings []model.Listing
	err := r.db.Where(notExpired).Where("security_id = ? AND security_type = ?", securityID, securityType).Find(&listings).Error
	return listings, err
}

func (r *ListingRepository) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	var prices []model.ListingDailyPrice
	err := r.db.Where("listing_id = ?", listingID).Order("date DESC").Limit(days).Find(&prices).Error
	return prices, err
}

// ListByExchange returns the listings of an exchange, of one security type
// unless that is empty.
func (r *ListingRepository) ListByExchange(exchangeID uint64, securityType string) ([]model.Listing, error) {
	var listings []model.Listing
	q := r.db.Where(notExpired).Where("exchange_id = ?", exchangeID)
	if securityType != "" {
		q = q.Where("security_type = ?", securityType)
	}
	err := q.Order("id").Find(&listings).Error
	return listings, err
}

// securityTables maps a listing's security type to the table of the security.
var securityTables = map[string]string{
	"stock": "stocks", "futures": "futures_contracts", "forex": "forex_pairs", "option": "options",
}

// Tickers returns the ticker of each listing, keyed by listing ID. It needs one
// query per security type, however many listings there are.
func (r *ListingRepository) Tickers(listings ...model.Listing) (map[uint64]string, error) {
	securityIDs := make(map[string][]uint64)
	for _, l := range listings {
		securityIDs[l.SecurityType] = append(securityIDs[l.SecurityType], l.SecurityID)
	}
	type security struct {
		kind string
		id   uint64
	}
	bySecurity := make(map[security]string, len(listings))
	for kind, ids := range securityIDs {
		table, ok := securityTables[kind]
		if !ok {
			continue
		}
		var rows []struct {
			ID     uint64
			Ticker string
		}
		if err := r.db.Table(table).Select("id, ticker").Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			bySecurity[security{kind, row.ID}] = row.Ticker
		}
	}
	tickers := make(map[uint64]string, len(listings))
	for _, l := range listings {
		tickers[l.ID] = bySecurity[security{l.SecurityType, l.SecurityID}]
	}
	return tickers, nil
}

// Ticker returns the ticker of one listing, or "" if it cannot be found.
func (r *ListingRepository) Ticker(listing *model.Listing) string {
	tickers, err := r.Tickers(*listing)
	if err != nil {
		return ""
	}
	return tickers[listing.ID]
}
