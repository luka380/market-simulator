package pricing

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
)

func near(t *testing.T, what string, got, want, tolerance float64) {
	t.Helper()
	if math.Abs(got-want) > tolerance {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Reference values: the standard textbook example with S=42, K=40, sigma=0.2 and
// half a year has d1 = 0.4157 without interest.
func TestOptionPremium(t *testing.T) {
	near(t, "call", OptionPremium("CALL", 42, 40, 0.2, 0.5), 3.4470, 0.0005)
	near(t, "put", OptionPremium("PUT", 42, 40, 0.2, 0.5), 1.4470, 0.0005)
	near(t, "call at the money", OptionPremium("CALL", 100, 100, 0.2, 1), 7.9656, 0.0005)
	near(t, "call on the last day", OptionPremium("CALL", 110, 100, 0.3, 0), 10, 0)
	near(t, "put on the last day", OptionPremium("PUT", 110, 100, 0.3, 0), 0, 0)
	if near, far := OptionPremium("PUT", 100, 100, 0.3, 0.1), OptionPremium("PUT", 100, 100, 0.3, 0.5); near >= far {
		t.Errorf("a longer option is not dearer: %v and %v", near, far)
	}
	if calm, wild := OptionPremium("CALL", 100, 110, 0.2, 0.2), OptionPremium("CALL", 100, 110, 0.5, 0.2); calm >= wild {
		t.Errorf("volatility does not raise the premium: %v and %v", calm, wild)
	}
}

func TestVolatilityReactsToMoves(t *testing.T) {
	if fell, rose := VolatilityAfter(100, -0.05), VolatilityAfter(100, 0.05); !(fell > Volatility(100) && Volatility(100) > rose) {
		t.Errorf("after a fall %v, usually %v, after a rise %v", fell, Volatility(100), rose)
	}
}

func TestFuturesConvergeToTheCommodity(t *testing.T) {
	if gold := FuturePrice("GCM26", 2300, 0.5); gold <= 2300 {
		t.Errorf("gold in half a year costs %v, want more than now", gold)
	}
	if oil := FuturePrice("CLM26", 70, 0.5); oil >= 70 {
		t.Errorf("oil in half a year costs %v, want less than now", oil)
	}
	near(t, "gold on the settlement date", FuturePrice("GCM26", 2300, 0), 2300, 0)
	near(t, "spot", SpotPrice("CLM26", FuturePrice("CLM26", 70, 0.5), 0.5), 70, 1e-9)
}

func TestFairValuesDriftTogether(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	price := func(id, security uint64, kind string, value float64) model.Listing {
		return model.Listing{ID: id, SecurityID: security, SecurityType: kind, Price: decimal.NewFromFloat(value)}
	}
	known := &Securities{
		Futures: map[uint64]model.FuturesContract{
			1: {Ticker: "GCG26", SettlementDate: now.AddDate(0, 1, 0)}, 2: {Ticker: "GCM26", SettlementDate: now.AddDate(0, 5, 0)},
		},
		Forex: map[uint64]model.ForexPair{
			1: {BaseCurrency: "EUR", QuoteCurrency: "USD"}, 2: {BaseCurrency: "JPY", QuoteCurrency: "USD"}, 3: {BaseCurrency: "EUR", QuoteCurrency: "JPY"},
		},
		Options: map[uint64]model.Option{1: {StockID: 1, OptionType: "CALL", StrikePrice: decimal.NewFromInt(100),
			ImpliedVolatility: decimal.NewFromFloat(0.3), SettlementDate: now.AddDate(0, 3, 0)}},
	}
	listings := []model.Listing{
		price(1, 1, "stock", 99), price(2, 1, "stock", 101), price(3, 2, "stock", 50),
		price(4, 1, "futures", 2300), price(5, 2, "futures", 2340),
		price(6, 1, "forex", 1.08), price(7, 2, "forex", 0.0067), price(8, 3, "forex", 161),
		price(9, 1, "option", 5),
	}
	run := func(seed int64, days int) map[uint64]float64 {
		fair := NewFairValues(rand.New(rand.NewSource(seed)))
		values := fair.Update(now, listings, known)
		for day := 1; day <= days; day++ {
			values = fair.Update(now.AddDate(0, 0, day), listings, known)
		}
		return values
	}

	start := run(1, 0)
	near(t, "stock at the start", start[1], 100, 1e-9)
	near(t, "euro at the start", start[6], 1.08, 1e-9)
	near(t, "option at the start", start[9], OptionPremium("CALL", 100, 100, 0.3, 90.0/365), 1e-9)

	later := run(1, 20)
	if later[1] != later[2] {
		t.Errorf("one stock has two fair values: %v and %v", later[1], later[2])
	}
	if later[4] >= later[5] {
		t.Errorf("gold: the later contract is worth %v, the earlier %v", later[5], later[4])
	}
	near(t, "euro in yen", later[8], later[6]/later[7], 1e-9)
	for _, l := range listings {
		if later[l.ID] <= 0 || later[l.ID] == start[l.ID] {
			t.Errorf("listing %d: %v after 20 days, %v at the start", l.ID, later[l.ID], start[l.ID])
		}
	}

	// Over many markets the values stay where they were on average.
	const markets = 2000
	sum, squares := 0.0, 0.0
	for seed := range int64(markets) {
		change := math.Log(run(seed, 20)[3] / 50)
		sum += change
		squares += change * change
	}
	near(t, "average change in 20 days", sum/markets, 0, 0.01)
	near(t, "deviation in 20 days", math.Sqrt(squares/markets), Volatility(50)*math.Sqrt(20.0/365), 0.01)
}
