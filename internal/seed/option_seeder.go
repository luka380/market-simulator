package seed

import (
	"fmt"
	"math/rand"
	"slices"
	"time"

	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SeedOptions generates options for the first maxStocks stocks (by DB insertion order).
// For each stock it generates 11 settlement dates × 11 strike prices × 2 option types = 242 options.
// With the default maxStocks=50 that is ~12,100 options total.
// Stocks that already have options are left alone; the market replaces those that
// expire.
// Returns the number of options added and any error.
func SeedOptions(db *gorm.DB, maxStocks int, today time.Time) (int, error) {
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

	// Tickers contain the settlement date, which is counted from today. Stocks
	// that have options keep them, or every later start would add another set.
	var withOptions []uint64
	if err := db.Model(&model.Option{}).Distinct().Pluck("stock_id", &withOptions).Error; err != nil {
		return 0, fmt.Errorf("load existing options: %w", err)
	}
	stocks = slices.DeleteFunc(stocks, func(s model.Stock) bool { return slices.Contains(withOptions, s.ID) })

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
		stockPrice := sectorMidPrices[stock.Sector]
		if stockPrice == 0 {
			stockPrice = 100.0 // fallback for unknown sectors
		}
		for _, settlement := range contracts.SettlementDates(today) {
			for _, option := range contracts.NewSeries(&stock, stockPrice, settlement, today) {
				option.OpenInterest = int64(100 + rng.Intn(9901)) // 100 to 10000
				batch = append(batch, &option)
				if len(batch) >= batchSize {
					if err := flushBatch(); err != nil {
						return total, fmt.Errorf("batch insert: %w", err)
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
