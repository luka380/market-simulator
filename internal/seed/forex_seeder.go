package seed

import (
	"fmt"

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

// majorCurrencies are the dollar and the currencies that are traded most against it.
var majorCurrencies = map[string]bool{
	"USD": true,
	"EUR": true,
	"JPY": true,
	"GBP": true,
	"CHF": true,
}

var allCurrencies = []string{"USD", "EUR", "GBP", "CHF", "JPY", "CAD", "AUD", "RSD"}

// classifyLiquidity estimates how much a pair is traded, until the volumes of
// the first day show it.
func classifyLiquidity(base, quote string) string {
	switch {
	case base == "RSD" || quote == "RSD":
		return "low"
	case (base == "USD" || quote == "USD") && majorCurrencies[base] && majorCurrencies[quote]:
		return "high"
	default:
		return "medium"
	}
}

// forexMIC is the Tokyo Financial Exchange, which trades currency pairs.
const forexMIC = "XTFF"

// SeedForexPairs generates all 56 permutations of the 8 supported currencies
// and upserts them into the database. Returns the number of pairs seeded.
func SeedForexPairs(db *gorm.DB) (int, error) {
	exchangeRepo := repository.NewExchangeRepository(db)
	forexRepo := repository.NewForexRepository(db)

	exchange, err := exchangeRepo.FindByMIC(forexMIC)
	if err != nil {
		return 0, fmt.Errorf("find the exchange for currency pairs: %w", err)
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
				ExchangeID:    exchange.ID,
			}

			if err := forexRepo.Upsert(pair); err != nil {
				return count, fmt.Errorf("upsert %s: %w", ticker, err)
			}
			count++
		}
	}

	return count, nil
}
