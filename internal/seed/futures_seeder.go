package seed

import (
	"fmt"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"gorm.io/gorm"
)

type commodityDef struct {
	Code         string
	Name         string
	ContractSize int64
	ContractUnit string
	PriceUSD     float64
	ExchangeMIC  string
}

var commodities = []commodityDef{
	{"CL", "Crude Oil Futures", 1000, "Barrel", 70.0, "XNYM"},
	{"NG", "Natural Gas Futures", 10000, "MMBtu", 2.50, "XNYM"},
	{"GC", "Gold Futures", 100, "Troy Ounce", 2300.0, "XNYM"},
	{"SI", "Silver Futures", 5000, "Troy Ounce", 28.0, "XNYM"},
	{"HG", "Copper Futures", 25000, "Pound", 4.20, "XNYM"},
	{"PL", "Platinum Futures", 50, "Troy Ounce", 1000.0, "XNYM"},
	{"PA", "Palladium Futures", 100, "Troy Ounce", 950.0, "XNYM"},
	{"ZW", "Wheat Futures", 5000, "Bushel", 5.50, "XCME"},
	{"ZC", "Corn Futures", 5000, "Bushel", 4.50, "XCME"},
	{"ZS", "Soybean Futures", 5000, "Bushel", 12.50, "XCME"},
	{"KC", "Coffee Futures", 37500, "Pound", 1.80, "IFUS"},
	{"SB", "Sugar Futures", 112000, "Pound", 0.22, "IFUS"},
	{"CT", "Cotton Futures", 50000, "Pound", 0.82, "IFUS"},
	{"CC", "Cocoa Futures", 10, "Metric Ton", 8500.0, "IFUS"},
	{"LE", "Live Cattle Futures", 40000, "Pound", 1.85, "XCME"},
	{"HE", "Lean Hog Futures", 40000, "Pound", 0.90, "XCME"},
	{"LB", "Lumber Futures", 27500, "Board Feet", 550.0, "XCME"},
}

// monthLetter maps month number (1-12) to the standard futures month letter code.
var monthLetter = map[int]string{
	1:  "F",
	2:  "G",
	3:  "H",
	4:  "J",
	5:  "K",
	6:  "M",
	7:  "N",
	8:  "Q",
	9:  "U",
	10: "V",
	11: "X",
	12: "Z",
}

// SeedFutures adds futures contracts to a database that has none.
// It spreads count contracts evenly over the commodities. Those of one commodity
// settle in different months of the next year, as evenly spaced as possible.
// Returns the number of contracts seeded and any error.
func SeedFutures(db *gorm.DB, count int, today time.Time) (int, error) {
	futuresRepo := repository.NewFuturesRepository(db)
	exchangeRepo := repository.NewExchangeRepository(db)

	// Tickers contain the settlement month, which is counted from today. Later
	// starts keep the first set instead of adding another one.
	if existing, err := futuresRepo.Count(); err != nil || existing > 0 {
		return 0, err
	}

	// Preload all exchanges for fallback lookup.
	allExchanges, err := exchangeRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("futures seeder: list exchanges: %w", err)
	}
	if len(allExchanges) == 0 {
		return 0, fmt.Errorf("futures seeder: no exchanges found; run exchange seeder first")
	}

	// Helper: resolve exchange by MIC, falling back to first available exchange.
	resolveExchange := func(mic string) *model.StockExchange {
		ex, err := exchangeRepo.FindByMIC(mic)
		if err == nil {
			return ex
		}
		return &allExchanges[0]
	}

	if most := len(commodities) * 12; count > most {
		return 0, fmt.Errorf("futures seeder: %d contracts requested, at most %d are possible", count, most)
	}
	// Counted from the first of the month: a month after January 31 is March 3.
	thisMonth := time.Date(today.UTC().Year(), today.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)

	seeded := 0
	for i, c := range commodities {
		ex := resolveExchange(c.ExchangeMIC)

		contracts := count / len(commodities)
		if i < count%len(commodities) {
			contracts++
		}
		for n := range contracts {
			// Commodities start in different months, so that some contract
			// settles in every month of the year.
			offsetMonths := 1 + (i+n*12/contracts)%12
			settlementTime := thisMonth.AddDate(0, offsetMonths, 0)
			month := int(settlementTime.Month())
			year := settlementTime.Year()

			letter, ok := monthLetter[month]
			if !ok {
				return seeded, fmt.Errorf("futures seeder: no month letter for month %d", month)
			}
			// Ticker format: {Code}{MonthLetter}{YY}, e.g. "CLN26"
			ticker := fmt.Sprintf("%s%s%02d", c.Code, letter, year%100)

			// Settlement date: first day of the settlement month.
			settlement := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)

			contract := &model.FuturesContract{
				Ticker:         ticker,
				Name:           fmt.Sprintf("%s (%s %d)", c.Name, settlement.Month().String()[:3], year),
				ContractSize:   c.ContractSize,
				ContractUnit:   c.ContractUnit,
				SettlementDate: settlement,
				ExchangeID:     ex.ID,
			}

			if err := futuresRepo.Upsert(contract); err != nil {
				return seeded, fmt.Errorf("futures seeder: upsert %s: %w", ticker, err)
			}
			seeded++
		}
	}

	return seeded, nil
}
