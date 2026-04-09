package seed

import (
	"fmt"
	"time"
	"unicode"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// sectorMidPrices maps a stock sector to its representative midpoint price in USD.
var sectorMidPrices = map[string]float64{
	"Technology": 260.0,
	"Energy":     107.0,
	"Finance":    165.0,
	"Healthcare": 205.0,
	"Consumer":   77.0,
	"Industrial": 135.0,
	"Materials":  55.0,
	"Utilities":  47.0,
}

// futuresPrefixPrices maps a futures commodity code prefix to its representative price in USD.
var futuresPrefixPrices = map[string]float64{
	"CL": 70.0,
	"NG": 2.50,
	"GC": 2300.0,
	"SI": 28.0,
	"HG": 4.20,
	"PL": 1000.0,
	"PA": 950.0,
	"ZW": 5.50,
	"ZC": 4.50,
	"ZS": 12.50,
	"KC": 1.80,
	"SB": 0.22,
	"CT": 0.82,
	"CC": 8500.0,
	"LE": 1.85,
	"HE": 0.90,
	"LB": 550.0,
}

// extractFuturesPrefix returns the commodity code prefix from a futures ticker
// by stripping the trailing month letter and 2-digit year (e.g. "CLN26" -> "CL").
func extractFuturesPrefix(ticker string) string {
	// Walk backwards: skip 2 digits (year), then one letter (month code).
	// Everything before that is the prefix.
	runes := []rune(ticker)
	n := len(runes)
	if n < 3 {
		return ticker
	}
	// Last 2 chars must be digits (year).
	if !unicode.IsDigit(runes[n-1]) || !unicode.IsDigit(runes[n-2]) {
		return ticker
	}
	// Char before the 2 digits must be the month letter (uppercase).
	if !unicode.IsUpper(runes[n-3]) {
		return ticker
	}
	return string(runes[:n-3])
}

// SeedListings creates one Listing per security (stock, futures, forex, option).
// It loads all securities from the DB and upserts listings using batch insert.
// Returns the total number of listings seeded and any error.
func SeedListings(db *gorm.DB) (int, error) {
	stockRepo := repository.NewStockRepository(db)
	futuresRepo := repository.NewFuturesRepository(db)
	forexRepo := repository.NewForexRepository(db)
	optionRepo := repository.NewOptionRepository(db)

	stocks, err := stockRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("listing seeder: list stocks: %w", err)
	}

	futures, err := futuresRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("listing seeder: list futures: %w", err)
	}

	forexPairs, err := forexRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("listing seeder: list forex pairs: %w", err)
	}

	options, err := optionRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("listing seeder: list options: %w", err)
	}

	now := time.Now().UTC()

	// Build a map of stockID -> exchangeID for option listing exchange resolution.
	stockExchangeMap := make(map[uint64]uint64, len(stocks))
	for _, s := range stocks {
		stockExchangeMap[s.ID] = s.ExchangeID
	}

	var listings []model.Listing

	// --- Stocks ---
	for _, s := range stocks {
		midPrice, ok := sectorMidPrices[s.Sector]
		if !ok {
			midPrice = 100.0 // safe fallback
		}
		price := decimal.NewFromFloat(midPrice)
		high := decimal.NewFromFloat(midPrice * 1.02)
		low := decimal.NewFromFloat(midPrice * 0.98)

		listings = append(listings, model.Listing{
			SecurityID:   s.ID,
			SecurityType: "stock",
			ExchangeID:   s.ExchangeID,
			Price:        price,
			High:         high,
			Low:          low,
			Change:       decimal.Zero,
			Volume:       0,
			LastRefresh:  now,
		})
	}

	// --- Futures ---
	for _, fc := range futures {
		prefix := extractFuturesPrefix(fc.Ticker)
		basePrice, ok := futuresPrefixPrices[prefix]
		if !ok {
			basePrice = 100.0 // safe fallback
		}
		price := decimal.NewFromFloat(basePrice)
		high := decimal.NewFromFloat(basePrice * 1.01)
		low := decimal.NewFromFloat(basePrice * 0.99)

		listings = append(listings, model.Listing{
			SecurityID:   fc.ID,
			SecurityType: "futures",
			ExchangeID:   fc.ExchangeID,
			Price:        price,
			High:         high,
			Low:          low,
			Change:       decimal.Zero,
			Volume:       0,
			LastRefresh:  now,
		})
	}

	// --- Forex Pairs ---
	for _, fp := range forexPairs {
		baseRate, baseOK := usdRates[fp.BaseCurrency]
		quoteRate, quoteOK := usdRates[fp.QuoteCurrency]
		var rate float64
		if baseOK && quoteOK && quoteRate != 0 {
			rate = baseRate / quoteRate
		} else {
			rate = 1.0 // safe fallback
		}
		price := decimal.NewFromFloat(rate)
		high := decimal.NewFromFloat(rate * 1.001)
		low := decimal.NewFromFloat(rate * 0.999)

		listings = append(listings, model.Listing{
			SecurityID:   fp.ID,
			SecurityType: "forex",
			ExchangeID:   fp.ExchangeID,
			Price:        price,
			High:         high,
			Low:          low,
			Change:       decimal.Zero,
			Volume:       0,
			LastRefresh:  now,
		})
	}

	// --- Options ---
	for _, opt := range options {
		premium := opt.Premium
		high := premium.Mul(decimal.NewFromFloat(1.05))
		low := premium.Mul(decimal.NewFromFloat(0.95))

		exchID := stockExchangeMap[opt.StockID]

		listings = append(listings, model.Listing{
			SecurityID:   opt.ID,
			SecurityType: "option",
			ExchangeID:   exchID,
			Price:        premium,
			High:         high,
			Low:          low,
			Change:       decimal.Zero,
			Volume:       0,
			LastRefresh:  now,
		})
	}

	if len(listings) == 0 {
		return 0, nil
	}

	// Batch upsert with ON CONFLICT update.
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "security_id"}, {Name: "security_type"}, {Name: "exchange_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"price", "high", "low", "change", "volume", "last_refresh"}),
	}).CreateInBatches(listings, 500)
	if result.Error != nil {
		return 0, fmt.Errorf("listing seeder: batch upsert: %w", result.Error)
	}

	return len(listings), nil
}
