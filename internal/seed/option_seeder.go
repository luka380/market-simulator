package seed

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// sectorMidprice maps each sector to the midpoint of its price range.
// Midpoints are derived from sectorPriceRanges: (min+max)/2.
// Technology: (20+500)/2=260, Energy: (15+200)/2=107.5≈107,
// Finance: (30+300)/2=165, Healthcare: (10+400)/2=205,
// Consumer: (5+150)/2=77.5≈77, Industrial: (20+250)/2=135,
// Materials: (10+100)/2=55, Utilities: (15+80)/2=47.5≈47.
var sectorMidprice = map[string]float64{
	"Technology": 260.0,
	"Energy":     107.0,
	"Finance":    165.0,
	"Healthcare": 205.0,
	"Consumer":   77.0,
	"Industrial": 135.0,
	"Materials":  55.0,
	"Utilities":  47.0,
}

// SeedOptions generates and upserts options for the first maxStocks stocks (by DB insertion order).
// For each stock it generates 11 settlement dates × 11 strike prices × 2 option types = 242 options.
// With the default maxStocks=50 that is ~12,100 options total.
// Uses batch insert with ON CONFLICT on ticker for idempotency.
// Returns the total number of options upserted and any error.
func SeedOptions(db *gorm.DB, maxStocks int) (int, error) {
	// Load all stocks ordered by ID so "first N" is deterministic.
	var stocks []model.Stock
	if err := db.Order("id ASC").Find(&stocks).Error; err != nil {
		return 0, fmt.Errorf("load stocks: %w", err)
	}
	if len(stocks) == 0 {
		return 0, fmt.Errorf("no stocks found; seed stocks first")
	}

	if maxStocks > 0 && maxStocks < len(stocks) {
		stocks = stocks[:maxStocks]
	}

	now := time.Now().UTC().Truncate(24 * time.Hour)

	// Build the 11 settlement dates:
	// 5 near-term (every 6 days from now: days 6,12,18,24,30)
	// 6 far-term (every 30 days after that: days 60,90,120,150,180,210)
	settlementDates := make([]time.Time, 0, 11)
	for i := 1; i <= 5; i++ {
		settlementDates = append(settlementDates, now.AddDate(0, 0, i*6))
	}
	for i := 1; i <= 6; i++ {
		settlementDates = append(settlementDates, now.AddDate(0, 0, i*30+30))
	}

	// Deterministic RNG for open interest (seed 44).
	//nolint:gosec
	rng := rand.New(rand.NewSource(44))

	const batchSize = 500
	batch := make([]*model.Option, 0, batchSize)
	total := 0

	flushBatch := func() error {
		if len(batch) == 0 {
			return nil
		}
		result := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "ticker"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "stock_id", "option_type", "strike_price", "implied_volatility", "premium", "open_interest", "settlement_date"}),
		}).CreateInBatches(batch, batchSize)
		if result.Error != nil {
			return result.Error
		}
		total += len(batch)
		batch = batch[:0]
		return nil
	}

	for _, stock := range stocks {
		stockPrice := sectorMidprice[stock.Sector]
		if stockPrice == 0 {
			stockPrice = 100.0 // fallback for unknown sectors
		}

		// Implied volatility: cheaper stocks have higher IV.
		// iv = 0.2 + (1.0 - stockPrice/500.0) * 0.3, clamped to [0.15, 0.60]
		iv := 0.2 + (1.0-stockPrice/500.0)*0.3
		if iv < 0.15 {
			iv = 0.15
		}
		if iv > 0.60 {
			iv = 0.60
		}
		ivDecimal := decimal.NewFromFloat(iv).Round(6)

		// Round stock price to nearest integer for strike calculation.
		baseStrike := int(stockPrice + 0.5)

		for _, settlementDate := range settlementDates {
			daysToExpiry := int(settlementDate.Sub(now).Hours() / 24)

			// 11 strike prices: base-5 through base+5
			for offset := -5; offset <= 5; offset++ {
				strikeInt := baseStrike + offset
				if strikeInt <= 0 {
					strikeInt = 1
				}
				strikeFloat := float64(strikeInt)
				strikeDec := decimal.NewFromFloat(strikeFloat)

				timeValue := float64(daysToExpiry) * 0.01 * stockPrice / 365.0

				for _, optType := range []string{"CALL", "PUT"} {
					var intrinsic float64
					if optType == "CALL" {
						intrinsic = stockPrice - strikeFloat
					} else {
						intrinsic = strikeFloat - stockPrice
					}
					if intrinsic < 0 {
						intrinsic = 0
					}
					premium := intrinsic + timeValue
					if premium < 0.05 {
						premium = 0.05
					}
					premiumDec := decimal.NewFromFloat(premium).Round(4)

					// Open interest: deterministic random 100–10000
					openInterest := int64(100 + rng.Intn(9901))

					// Ticker: {STOCK_TICKER}{YYMMDD}{C|P}{strike_cents_8_digits}
					// strike_cents_8_digits = strike * 100, zero-padded to 8 digits
					dateStr := settlementDate.Format("060102")
					optChar := "C"
					if optType == "PUT" {
						optChar = "P"
					}
					strikeCents := strikeInt * 100
					ticker := fmt.Sprintf("%s%s%s%08d", stock.Ticker, dateStr, optChar, strikeCents)

					name := fmt.Sprintf("%s %s $%d %s", stock.Name, settlementDate.Format("Jan 2006"), strikeInt, optType)

					option := &model.Option{
						Ticker:            ticker,
						Name:              name,
						StockID:           stock.ID,
						OptionType:        optType,
						StrikePrice:       strikeDec,
						ImpliedVolatility: ivDecimal,
						Premium:           premiumDec,
						OpenInterest:      openInterest,
						SettlementDate:    settlementDate,
					}

					batch = append(batch, option)
					if len(batch) >= batchSize {
						if err := flushBatch(); err != nil {
							return total, fmt.Errorf("batch insert: %w", err)
						}
					}
				}
			}
		}
	}

	// Flush remaining options.
	if err := flushBatch(); err != nil {
		return total, fmt.Errorf("final batch insert: %w", err)
	}

	return total, nil
}
