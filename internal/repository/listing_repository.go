package repository

import (
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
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

func (r *ListingRepository) GetByID(id uint64) (*model.Listing, error) {
	var listing model.Listing
	err := r.db.First(&listing, id).Error
	return &listing, err
}

// FindByTicker returns what is traded under a ticker on an exchange, whatever
// type of security it is.
func (r *ListingRepository) FindByTicker(exchangeID uint64, ticker string) (*model.Listing, error) {
	named := r.db.Where("1 = 0")
	for _, kind := range slices.Sorted(maps.Keys(securityTables)) {
		names := []string{ticker}
		if kind == "forex" {
			names = append(names, PairTicker(ticker))
		}
		named = named.Or("security_type = ? AND security_id IN (?)", kind, r.db.Table(securityTables[kind]).Select("id").Where("ticker IN ?", names))
	}
	var listing model.Listing
	err := r.db.Where(notExpired).Where("exchange_id = ?", exchangeID).Where(named).First(&listing).Error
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

// UpdatePrices stores the prices of the given listings. The change and the
// highest and lowest price of the day follow from them and are set in place too.
func (r *ListingRepository) UpdatePrices(listings []model.Listing) error {
	if len(listings) == 0 {
		return nil
	}
	now := time.Now()
	return r.db.Transaction(func(tx *gorm.DB) error {
		for i := range listings {
			l := &listings[i]
			l.Change, l.LastRefresh = l.Price.Sub(l.PreviousClose), now
			l.High = decimal.Max(l.High, l.Price)
			if l.Low.IsZero() || l.Price.LessThan(l.Low) {
				l.Low = l.Price
			}
			// A trade may have set a new high or low since the listing was read.
			if err := tx.Model(&model.Listing{}).Where("id = ?", l.ID).UpdateColumns(map[string]any{
				"price": l.Price, "change": gorm.Expr("? - previous_close", l.Price), "last_refresh": now, "version": gorm.Expr("version + 1"),
				"high": gorm.Expr("CASE WHEN high < ? THEN ? ELSE high END", l.Price, l.Price),
				"low":  gorm.Expr("CASE WHEN low > ? OR low = 0 THEN ? ELSE low END", l.Price, l.Price),
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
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
