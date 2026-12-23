package protocol_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

func TestMarketListsCanBeFiltered(t *testing.T) {
	x := newExchange(t)
	testutil.Listing(t, x.db, "OTH", "50")
	add := func(value any) {
		t.Helper()
		if err := x.db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	x.db.Exec("UPDATE stocks SET name = '100% Other_Co' WHERE ticker = 'OTH'")
	x.db.Exec("UPDATE stock_exchanges SET currency = 'EUR', polity = 'Elsewhere' WHERE acronym = 'OTH'")
	june, july := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	future := func(id, exchange uint64, ticker string, date time.Time) {
		add(&model.FuturesContract{ID: id, Ticker: ticker, Name: ticker, ContractSize: 1, ContractUnit: "u", ExchangeID: exchange, SettlementDate: date})
	}
	option := func(id, stock uint64, ticker, kind string, date time.Time) {
		add(&model.Option{ID: id, Ticker: ticker, Name: ticker, StockID: stock, OptionType: kind, SettlementDate: date})
	}
	future(1, 1, "F1", june)
	future(2, 2, "F2", july)
	future(3, 1, "OLD", june)
	option(1, 1, "O1", "CALL", june)
	option(2, 1, "O2", "PUT", july)
	option(3, 2, "O3", "CALL", july)
	option(4, 1, "OLD", "CALL", june)
	for id, kind := range map[uint64]string{3: "futures", 4: "option"} {
		add(&model.Listing{SecurityType: kind, SecurityID: id, ExchangeID: 1, ExpiredAt: &june})
	}
	add(&model.ForexPair{Ticker: "EURUSD", Name: "a", BaseCurrency: "EUR", QuoteCurrency: "USD", Liquidity: "high", ExchangeID: 1})
	add(&model.ForexPair{Ticker: "JPYUSD", Name: "b", BaseCurrency: "JPY", QuoteCurrency: "USD", Liquidity: "low", ExchangeID: 1})

	for query, want := range map[string][]string{
		"stocks":                               {"TST", "OTH"},
		"stocks?search=other_co":               {"OTH"},
		"stocks?search=0%25":                   {"OTH"},
		"stocks?search=%25":                    {"OTH"},
		"stocks?search=ts":                     {"TST"},
		"exchanges?currency=EUR":               {"OTH"},
		"exchanges?polity=Testland":            {"TST"},
		"exchanges?search=xoth":                {"OTH"},
		"futures":                              {"F1", "F2"},
		"futures?exchange_id=2":                {"F2"},
		"futures?settlement_before=2026-07-01": {"F1"},
		"options":                              {"O1", "O2", "O3"},
		"options?stock_ticker=OTH":             {"O3"},
		"options?option_type=put":              {"O2"},
		"options?settlement_date=2026-07-01":   {"O2", "O3"},
		"options?stock_id=1&option_type=CALL":  {"O1"},
		"forex?base_currency=eur":              {"EURUSD"},
		"forex?liquidity=low":                  {"JPYUSD"},
	} {
		_, body := x.send("GET", "/api/market/"+query, "X-API-Key", x.bank.APIKey, "")
		var answer struct {
			Data []struct{ Ticker, Acronym string }
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range answer.Data {
			got = append(got, row.Ticker+row.Acronym)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", query, got, want)
		}
	}
	for _, query := range []string{"futures?settlement_before=June", "options?option_type=both", "options?settlement_date=1", "futures?exchange_id=x"} {
		if got := x.status("GET", "/api/market/"+query, "X-API-Key", x.bank.APIKey, ""); got != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", query, got)
		}
	}
}
