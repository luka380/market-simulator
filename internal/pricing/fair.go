package pricing

import (
	"cmp"
	"maps"
	"math"
	"math/rand"
	"slices"
	"time"

	"github.com/market-simulator/internal/model"
)

// How much the fair values move in a year.
const (
	commodityVolatility = 0.25
	currencyVolatility  = 0.08
)

// maxStep limits how much time one step of the fair values can cover, so that a
// market that was off for months does not begin with a crash.
const maxStep = 24 * time.Hour

// Securities is what is known about everything that is listed, by ID.
type Securities struct {
	Futures map[uint64]model.FuturesContract
	Forex   map[uint64]model.ForexPair
	Options map[uint64]model.Option
}

// FairValues follows what each security is worth. The values drift at random,
// and market makers pull their prices towards them. Listings that belong
// together move together: one stock on several exchanges, all contracts on one
// commodity, all pairs of one currency.
type FairValues struct {
	rng  *rand.Rand
	last time.Time

	stocks      map[uint64]float64 // by stock
	commodities map[string]float64 // spot price by code
	currencies  map[string]float64 // value by currency; only ratios matter
}

func NewFairValues(rng *rand.Rand) *FairValues {
	return &FairValues{
		rng: rng, stocks: make(map[uint64]float64), commodities: make(map[string]float64), currencies: make(map[string]float64),
	}
}

// Update moves the fair values on to the given market time and returns them by
// listing. What was not listed before starts at its current market price.
func (f *FairValues) Update(now time.Time, listings []model.Listing, known *Securities) map[uint64]float64 {
	f.learn(now, listings, known)
	if !f.last.IsZero() {
		step := math.Sqrt(Years(f.last, minTime(now, f.last.Add(maxStep))))
		for _, id := range sorted(f.stocks) {
			f.stocks[id] *= f.move(Volatility(f.stocks[id]) * step)
		}
		for _, code := range sorted(f.commodities) {
			f.commodities[code] *= f.move(commodityVolatility * step)
		}
		for _, currency := range sorted(f.currencies) {
			f.currencies[currency] *= f.move(currencyVolatility * step)
		}
	}
	f.last = now

	values := make(map[uint64]float64, len(listings))
	for _, l := range listings {
		if value := f.of(now, &l, known); value > 0 {
			values[l.ID] = value
		}
	}
	return values
}

func (f *FairValues) move(deviation float64) float64 {
	return math.Exp(f.rng.NormFloat64()*deviation - deviation*deviation/2)
}

func (f *FairValues) of(now time.Time, l *model.Listing, known *Securities) float64 {
	switch l.SecurityType {
	case "stock":
		return f.stocks[l.SecurityID]
	case "futures":
		contract := known.Futures[l.SecurityID]
		return FuturePrice(contract.Ticker, f.commodities[CommodityCode(contract.Ticker)], Years(now, contract.SettlementDate))
	case "forex":
		pair := known.Forex[l.SecurityID]
		if quote := f.currencies[pair.QuoteCurrency]; quote > 0 {
			return f.currencies[pair.BaseCurrency] / quote
		}
	case "option":
		o := known.Options[l.SecurityID]
		return OptionPremium(o.OptionType, f.stocks[o.StockID], o.StrikePrice.InexactFloat64(),
			o.ImpliedVolatility.InexactFloat64(), Years(now, o.SettlementDate))
	}
	return 0
}

// learn takes the current prices as the fair values of everything that has none.
func (f *FairValues) learn(now time.Time, listings []model.Listing, known *Securities) {
	stocks, commodities := make(map[uint64][]float64), make(map[string][]float64)
	pairs := make(map[[2]string]float64)
	for _, l := range listings {
		price := l.Price.InexactFloat64()
		if price <= 0 {
			continue
		}
		switch l.SecurityType {
		case "stock":
			if _, ok := f.stocks[l.SecurityID]; !ok {
				stocks[l.SecurityID] = append(stocks[l.SecurityID], price)
			}
		case "futures":
			contract := known.Futures[l.SecurityID]
			code := CommodityCode(contract.Ticker)
			if _, ok := f.commodities[code]; !ok {
				commodities[code] = append(commodities[code], SpotPrice(contract.Ticker, price, Years(now, contract.SettlementDate)))
			}
		case "forex":
			pair := known.Forex[l.SecurityID]
			pairs[[2]string{pair.BaseCurrency, pair.QuoteCurrency}] = price
		}
	}
	for id, prices := range stocks {
		f.stocks[id] = mean(prices)
	}
	for code, prices := range commodities {
		f.commodities[code] = mean(prices)
	}
	if len(f.currencies) == 0 {
		// Every currency is valued in one of them.
		names := make(map[string]bool)
		for pair := range pairs {
			names[pair[0]], names[pair[1]] = true, true
		}
		base := "USD"
		if !names[base] && len(names) > 0 {
			base = sorted(names)[0]
		}
		for name := range names {
			if price, ok := pairs[[2]string{name, base}]; ok {
				f.currencies[name] = price
			}
		}
		if len(names) > 0 {
			f.currencies[base] = 1
		}
	}
}

func mean(values []float64) float64 {
	slices.Sort(values) // the same sum whatever the order was
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// sorted returns the keys of a map in ascending order. The random source must
// not depend on the order of a map.
func sorted[K cmp.Ordered, V any](m map[K]V) []K {
	return slices.Sorted(maps.Keys(m))
}
