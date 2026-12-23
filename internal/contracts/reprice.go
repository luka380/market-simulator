package contracts

import (
	"fmt"
	"math"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/pricing"
	"github.com/market-simulator/internal/repository"
)

const (
	// significantMove is the change of a stock price after which its options are
	// valued again. Otherwise that happens once a day.
	significantMove = 0.02
	// fewestStrikes is how many strike prices have to remain above and below the
	// stock price before a series gets new ones.
	fewestStrikes = 2
	// lastDays is when a series is too old for new strike prices.
	lastDays = 2 * day
	// unitsPerNewOption is how many units each of two market makers writes when an
	// option is added, so that it can be traded.
	unitsPerNewOption = 20
)

// Repricer keeps the options in line with their stocks.
type Repricer struct {
	db     *gorm.DB
	valued map[uint64]valuation // by stock
}

type valuation struct {
	price float64
	at    time.Time
}

func NewRepricer(db *gorm.DB) *Repricer {
	return &Repricer{db: db, valued: make(map[uint64]valuation)}
}

// Reprice recalculates the premiums and volatilities of the options on every
// stock that has moved significantly or was not valued today, and adds strike
// prices where the stock has left the old ones behind. It receives the current
// stock prices and reports whether anything changed.
func (r *Repricer) Reprice(now time.Time, prices map[uint64]float64) (changed bool, err error) {
	var stockIDs []uint64
	if err := r.db.Model(&model.Option{}).Distinct().Where("settlement_date > ?", now).Order("stock_id").Pluck("stock_id", &stockIDs).Error; err != nil {
		return false, err
	}
	for _, id := range stockIDs {
		price, last := prices[id], r.valued[id]
		if price <= 0 {
			continue
		}
		moved := 0.0
		if last.price > 0 {
			moved = price/last.price - 1
		}
		if !last.at.IsZero() && math.Abs(moved) < significantMove && now.Sub(last.at) < day {
			continue
		}
		if err := r.db.Transaction(func(tx *gorm.DB) error { return repriceStock(tx, id, price, moved, now) }); err != nil {
			return changed, fmt.Errorf("options on stock %d: %w", id, err)
		}
		r.valued[id], changed = valuation{price, now}, true
	}
	return changed, nil
}

func repriceStock(tx *gorm.DB, stockID uint64, price, moved float64, now time.Time) error {
	var options []model.Option
	if err := tx.Where("stock_id = ? AND settlement_date > ?", stockID, now).
		Order("settlement_date, strike_price, option_type").Find(&options).Error; err != nil {
		return err
	}
	volatility := pricing.VolatilityAfter(price, moved)
	for i := range options {
		value(&options[i], price, volatility, now)
		// Trades change only the open interest, which this leaves alone.
		if err := tx.Model(&model.Option{}).Where("id = ?", options[i].ID).UpdateColumns(map[string]any{
			"premium": options[i].Premium, "implied_volatility": options[i].ImpliedVolatility, "version": gorm.Expr("version + 1"),
		}).Error; err != nil {
			return err
		}
	}

	var stock model.Stock
	if err := tx.First(&stock, stockID).Error; err != nil {
		return err
	}
	for start := 0; start < len(options); {
		end := start
		for end < len(options) && options[end].SettlementDate.Equal(options[start].SettlementDate) {
			end++
		}
		if series := options[start:end]; series[0].SettlementDate.Sub(now) > lastDays {
			for _, strike := range missingStrikes(series, price) {
				if err := addStrike(tx, &stock, price, strike, &series[0], now); err != nil {
					return err
				}
			}
		}
		start = end
	}
	return nil
}

// missingStrikes returns new strike prices for a series, sorted by strike, that
// has too few of them left on one side of the stock price. They lie further
// apart than the first ones: a stock that has moved far usually goes on.
func missingStrikes(series []model.Option, price float64) []int {
	above, below := 0, 0
	for i := 0; i < len(series); i += 2 { // a call and a put have the same strike
		if series[i].StrikePrice.InexactFloat64() > price {
			above++
		} else {
			below++
		}
	}
	step := max(int(math.Round(price*significantMove)), 1)
	lowest, highest := int(series[0].StrikePrice.IntPart()), int(series[len(series)-1].StrikePrice.IntPart())
	var strikes []int
	if above < fewestStrikes {
		for strike := max(highest, int(price)) + step; above < strikesPerSide; strike += step {
			strikes = append(strikes, strike)
			above++
		}
	}
	if below < fewestStrikes {
		for strike := min(lowest, int(math.Ceil(price))) - step; below < strikesPerSide && strike > 0; strike -= step {
			strikes = append(strikes, strike)
			below++
		}
	}
	return strikes
}

// addStrike lists a call and a put where the rest of their series is listed.
func addStrike(tx *gorm.DB, stock *model.Stock, price float64, strike int, example *model.Option, now time.Time) error {
	var exchanges []uint64
	if err := tx.Model(&model.Listing{}).Where("security_type = 'option' AND security_id = ? AND expired_at IS NULL", example.ID).
		Order("id").Pluck("exchange_id", &exchanges).Error; err != nil {
		return err
	}
	options := newOptions(stock, price, strike, example.SettlementDate, now)
	if err := tx.Create(&options).Error; err != nil {
		return err
	}
	for i := range options {
		for _, exchange := range exchanges {
			listing := newListing("option", successor{options[i].ID, options[i].Premium}, exchange)
			if err := tx.Create(&listing).Error; err != nil {
				return err
			}
			if err := writeUnits(tx, listing.ID, options[i].Premium); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeUnits gives units of a new listing to two market makers.
func writeUnits(tx *gorm.DB, listingID uint64, price decimal.Decimal) error {
	var makers []uint64
	if err := tx.Model(&model.SimAgent{}).Where("archetype = 'market_maker'").Order("id").Pluck("id", &makers).Error; err != nil {
		return err
	}
	for i := range min(2, len(makers)) {
		maker := makers[(int(listingID)+i)%len(makers)] // different ones for each listing
		if err := tx.Create(&model.SimAgentHolding{AgentID: maker, ListingID: listingID, Quantity: unitsPerNewOption, AvgBuyPrice: price}).Error; err != nil {
			return err
		}
		if err := repository.NewMarketTotalRepository(tx).AddUnits(listingID, unitsPerNewOption); err != nil {
			return err
		}
	}
	return nil
}
