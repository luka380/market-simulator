package seed

import (
	"fmt"
	"math/rand"
	"sort"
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

// majorCrossListingMICs is the list of major exchange MIC codes for cross-listings.
var majorCrossListingMICs = []string{
	"XNYS", // NYSE
	"XNAS", // NASDAQ
	"XLON", // London
	"XJPX", // Tokyo
	"XHKG", // Hong Kong
	"XPAR", // Euronext Paris
	"XETR", // XETR (Frankfurt)
	"XSES", // Singapore
	"XASX", // Australia
	"XTSE", // Toronto
}

// sectorHomeCountries maps a sector to its home country Polity values (full names as stored in DB).
var sectorHomeCountries = map[string][]string{
	"Technology": {"United States"},
	"Energy":     {"United States", "United Kingdom"},
	"Finance":    {"United States", "United Kingdom"},
	"Healthcare": {"United States"},
	"Consumer":   {"United States", "United Kingdom", "Japan"},
	"Industrial": {"United States", "Germany", "Japan"},
	"Materials":  {"United States", "Australia", "Canada"},
	"Utilities":  {"United States"},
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

// assignExchangesForStock determines which exchanges a stock should be listed on,
// based on its rank among all stocks by outstanding shares (cap tier proxy).
// allShares is sorted ascending. rng is used for deterministic selection.
// Returns a slice of exchange IDs (home exchange first).
func assignExchangesForStock(
	stock model.Stock,
	allShares []int64,
	exchangesByAcronym map[string]*model.StockExchange,
	exchangesByCountry map[string][]*model.StockExchange,
	rng *rand.Rand,
) []uint64 {
	n := len(allShares)
	if n == 0 {
		return nil
	}

	// Find rank of this stock (0-based index in sorted ascending slice).
	rank := sort.Search(n, func(i int) bool { return allShares[i] >= stock.OutstandingShares })

	// Determine cap tier and number of exchanges.
	pct := float64(rank) / float64(n)
	var minEx, maxEx int
	switch {
	case pct >= 0.70: // top 30% by shares = large cap
		minEx, maxEx = 3, 5
	case pct >= 0.30: // middle 40% = mid cap
		minEx, maxEx = 2, 3
	default: // bottom 30% = small cap
		minEx, maxEx = 1, 2
	}
	numExchanges := minEx + rng.Intn(maxEx-minEx+1)

	// Pick home exchange from sector's country pool.
	homeCountries := sectorHomeCountries[stock.Sector]
	if len(homeCountries) == 0 {
		homeCountries = []string{"United States"}
	}

	// Pick a random home country from the sector pool.
	homeCountry := homeCountries[rng.Intn(len(homeCountries))]
	countryExchanges := exchangesByCountry[homeCountry]

	var homeExchangeID uint64
	if len(countryExchanges) > 0 {
		homeEx := countryExchanges[rng.Intn(len(countryExchanges))]
		homeExchangeID = homeEx.ID
	} else {
		// Fallback: use NYSE
		if ex := exchangesByAcronym["XNYS"]; ex != nil {
			homeExchangeID = ex.ID
		} else if ex := exchangesByAcronym["NYSE"]; ex != nil {
			homeExchangeID = ex.ID
		}
	}

	result := []uint64{homeExchangeID}

	if numExchanges <= 1 {
		return result
	}

	// Shuffle the major cross-listing MICs and pick additional exchanges.
	shuffled := make([]string, len(majorCrossListingMICs))
	copy(shuffled, majorCrossListingMICs)
	rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

	seen := map[uint64]bool{homeExchangeID: true}
	for _, mic := range shuffled {
		if len(result) >= numExchanges {
			break
		}
		ex := exchangesByAcronym[mic]
		if ex == nil {
			continue
		}
		if seen[ex.ID] {
			continue
		}
		seen[ex.ID] = true
		result = append(result, ex.ID)
	}

	return result
}

// SeedListings creates Listing rows per security (stocks get multiple listings based on cap tier).
// It loads all securities from the DB and upserts listings using batch insert.
// Returns the total number of listings seeded and any error.
func SeedListings(db *gorm.DB) (int, error) {
	stockRepo := repository.NewStockRepository(db)
	futuresRepo := repository.NewFuturesRepository(db)
	forexRepo := repository.NewForexRepository(db)
	optionRepo := repository.NewOptionRepository(db)
	exchangeRepo := repository.NewExchangeRepository(db)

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

	exchanges, err := exchangeRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("listing seeder: list exchanges: %w", err)
	}

	// Build lookup maps.
	// exchangesByAcronym indexes by both Acronym and MICCode for flexible lookup.
	exchangesByAcronym := make(map[string]*model.StockExchange, len(exchanges)*2)
	// exchangesByCountry indexes stock exchanges by Polity (full country name).
	exchangesByCountry := make(map[string][]*model.StockExchange)
	stockExchanges, err := stockExchangeMICs()
	if err != nil {
		return 0, err
	}
	for i := range exchanges {
		ex := &exchanges[i]
		exchangesByAcronym[ex.Acronym] = ex
		exchangesByAcronym[ex.MICCode] = ex
		if stockExchanges[ex.MICCode] {
			exchangesByCountry[ex.Polity] = append(exchangesByCountry[ex.Polity], ex)
		}
	}

	// Build sorted outstanding shares slice for cap-tier ranking.
	allShares := make([]int64, len(stocks))
	for i, s := range stocks {
		allShares[i] = s.OutstandingShares
	}
	sort.Slice(allShares, func(i, j int) bool { return allShares[i] < allShares[j] })

	// Deterministic RNG seeded with 55.
	rng := rand.New(rand.NewSource(55))

	now := time.Now().UTC()

	// stockHomeExchange maps stockID -> first (home) exchangeID for option listings.
	stockHomeExchange := make(map[uint64]uint64, len(stocks))

	var listings []model.Listing

	// --- Stocks (multiple listings per stock based on cap tier) ---
	for _, s := range stocks {
		midPrice, ok := sectorMidPrices[s.Sector]
		if !ok {
			midPrice = 100.0
		}
		price := decimal.NewFromFloat(midPrice)
		high := decimal.NewFromFloat(midPrice * 1.02)
		low := decimal.NewFromFloat(midPrice * 0.98)

		exchangeIDs := assignExchangesForStock(s, allShares, exchangesByAcronym, exchangesByCountry, rng)
		for i, exchID := range exchangeIDs {
			if exchID == 0 {
				continue
			}
			if i == 0 {
				stockHomeExchange[s.ID] = exchID
			}
			listings = append(listings, model.Listing{
				SecurityID:   s.ID,
				SecurityType: "stock",
				ExchangeID:   exchID,
				Price:        price,
				High:         high,
				Low:          low,
				Change:       decimal.Zero,
				Volume:       0,
				LastRefresh:  now,
			})
		}
	}

	// --- Futures ---
	for _, fc := range futures {
		prefix := extractFuturesPrefix(fc.Ticker)
		basePrice, ok := futuresPrefixPrices[prefix]
		if !ok {
			basePrice = 100.0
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
			rate = 1.0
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

		exchID := stockHomeExchange[opt.StockID]
		if exchID == 0 {
			if len(exchanges) > 0 {
				exchID = exchanges[0].ID
			} else {
				continue
			}
		}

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
	for i := range listings {
		listings[i].Open, listings[i].PreviousClose = listings[i].Price, listings[i].Price
	}

	// Listings that exist keep their price and volume: this runs on every start.
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "security_id"}, {Name: "security_type"}, {Name: "exchange_id"}},
		DoNothing: true,
	}).CreateInBatches(listings, 500)
	if result.Error != nil {
		return 0, fmt.Errorf("listing seeder: batch upsert: %w", result.Error)
	}

	return len(listings), nil
}
