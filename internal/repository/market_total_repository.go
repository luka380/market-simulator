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

// Started reports whether totals are being kept.
func (r *MarketTotalRepository) Started() (bool, error) {
	var count int64
	err := r.db.Model(&model.MarketTotal{}).Where("listing_id = ?", cashRow).Count(&count).Error
	return count > 0, err
}

// Start takes what the agents own now as the expected totals, for a market that
// was created before totals were kept. Call it before trading starts.
func (r *MarketTotalRepository) Start() error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if started, err := NewMarketTotalRepository(tx).Started(); err != nil || started {
			return err
		}
		var agents int64
		if err := tx.Model(&model.SimAgent{}).Count(&agents).Error; err != nil || agents == 0 {
			return err // a new market, whose seeding records the totals
		}
		if err := tx.Exec("INSERT INTO market_totals (listing_id, units, cash) SELECT listing_id, SUM(quantity), 0 FROM sim_agent_holdings GROUP BY listing_id").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO market_totals (listing_id, units, cash) SELECT 0, 0, SUM(cash_balance) FROM sim_agents").Error
	})
}
