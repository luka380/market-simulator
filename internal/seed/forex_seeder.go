package seed

import (
	"fmt"
	"strings"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"gorm.io/gorm"
)

// usdRates holds the value of 1 unit of each currency in USD.
var usdRates = map[string]float64{
	"USD": 1.0,
	"EUR": 1.08,
	"GBP": 1.27,
	"CHF": 1.14,
	"JPY": 0.00645,
	"CAD": 0.74,
	"AUD": 0.66,
	"RSD": 0.0093,
}

var currencyNames = map[string]string{
	"USD": "US Dollar",
	"EUR": "Euro",
	"GBP": "British Pound",
	"CHF": "Swiss Franc",
	"JPY": "Japanese Yen",
	"CAD": "Canadian Dollar",
	"AUD": "Australian Dollar",
	"RSD": "Serbian Dinar",
}

// majorCurrencies are the five currencies that form high-liquidity pairs with each other.
var majorCurrencies = map[string]bool{
	"USD": true,
	"EUR": true,
	"JPY": true,
	"GBP": true,
	"CHF": true,
}

var allCurrencies = []string{"USD", "EUR", "GBP", "CHF", "JPY", "CAD", "AUD", "RSD"}

func classifyLiquidity(base, quote string) string {
	if base == "RSD" || quote == "RSD" {
		return "low"
	}
	if majorCurrencies[base] && majorCurrencies[quote] {
		return "high"
	}
	return "medium"
}

// findForexExchange looks for a suitable forex exchange from the DB.
// It prefers exchanges with "FX" or "FOREX" in their acronym or name,
// falling back to the first available exchange.
func findForexExchange(repo *repository.ExchangeRepository) (uint64, error) {
	exchanges, err := repo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("list exchanges: %w", err)
	}
	if len(exchanges) == 0 {
		return 0, fmt.Errorf("no exchanges found in database; run exchange seeder first")
	}

	for _, ex := range exchanges {
		upper := strings.ToUpper(ex.Acronym + " " + ex.Name)
		if strings.Contains(upper, "FX") || strings.Contains(upper, "FOREX") {
			return ex.ID, nil
		}
	}

	// Fall back to the first exchange if no forex-specific exchange exists.
	return exchanges[0].ID, nil
}

// SeedForexPairs generates all 56 permutations of the 8 supported currencies
// and upserts them into the database. Returns the number of pairs seeded.
func SeedForexPairs(db *gorm.DB) (int, error) {
	exchangeRepo := repository.NewExchangeRepository(db)
	forexRepo := repository.NewForexRepository(db)

	exchangeID, err := findForexExchange(exchangeRepo)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, base := range allCurrencies {
		for _, quote := range allCurrencies {
			if base == quote {
				continue
			}

			ticker := base + "/" + quote
			name := fmt.Sprintf("%s to %s", currencyNames[base], currencyNames[quote])
			liquidity := classifyLiquidity(base, quote)

			pair := &model.ForexPair{
				Ticker:        ticker,
				Name:          name,
				BaseCurrency:  base,
				QuoteCurrency: quote,
				Liquidity:     liquidity,
				ExchangeID:    exchangeID,
			}

			if err := forexRepo.Upsert(pair); err != nil {
				return count, fmt.Errorf("upsert %s: %w", ticker, err)
			}
			count++
		}
	}

	return count, nil
}
