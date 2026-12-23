package repository

import (
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
)

// cashRow is the ListingID of the total that counts cash.
const cashRow = 0

type MarketTotalRepository struct {
	db *gorm.DB
}

func NewMarketTotalRepository(db *gorm.DB) *MarketTotalRepository {
	return &MarketTotalRepository{db: db}
}

// AddUnits records that units of a listing entered the simulated market, or left
// it if the number is negative.
func (r *MarketTotalRepository) AddUnits(listingID uint64, units int64) error {
	return r.add(model.MarketTotal{ListingID: listingID, Units: units})
}

// AddCash records that cash entered or left the simulated market.
func (r *MarketTotalRepository) AddCash(amount decimal.Decimal) error {
	return r.add(model.MarketTotal{ListingID: cashRow, Cash: amount})
}

func (r *MarketTotalRepository) add(change model.MarketTotal) error {
	return r.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "listing_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"units": gorm.Expr("market_totals.units + excluded.units"),
			"cash":  gorm.Expr("market_totals.cash + excluded.cash"),
		}),
	}).Create(&change).Error
}
