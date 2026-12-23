package protocol_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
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

func TestWebSocketStockListHasPages(t *testing.T) {
	x := newExchange(t)
	for _, ticker := range []string{"AAA", "BBB", "CCC"} {
		l := testutil.Listing(t, x.db, ticker, "50")
		x.db.Model(&model.Listing{}).Where("id = ?", l.ID).UpdateColumn("exchange_id", x.listing.ExchangeID)
	}
	c := x.dial()
	c.login(x.bank.APIKey)
	for name, test := range map[string]struct {
		params any
		want   []string
	}{
		"all":         {nil, []string{"TST", "AAA", "BBB", "CCC"}},
		"second page": {map[string]int{"page": 2, "per_page": 3}, []string{"CCC"}},
		"behind":      {map[string]int{"page": 3, "per_page": 3}, nil},
	} {
		raw, code := c.call("list_stocks", test.params)
		var stocks []struct{ Ticker string }
		if err := json.Unmarshal(raw, &stocks); err != nil || code != "" {
			t.Fatalf("%s: %s %v", name, code, err)
		}
		var got []string
		for _, s := range stocks {
			got = append(got, s.Ticker)
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
	if _, code := c.call("list_stocks", map[string]string{"page": "two"}); code != "validation_error" {
		t.Errorf("page \"two\": %q", code)
	}
}

func TestListingShowsItsTradingDay(t *testing.T) {
	x := newExchange(t)
	x.db.Exec("UPDATE listings SET open = 101, previous_close = 99")
	_, body := x.send("GET", "/api/market/listings/1", "X-API-Key", x.bank.APIKey, "")
	var answer struct {
		Data struct {
			Open          string
			PreviousClose string `json:"previous_close"`
		}
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Data.Open != "101" || answer.Data.PreviousClose != "99" {
		t.Errorf("%s: %v", body, err)
	}
}

func TestEverythingListedCanBeTraded(t *testing.T) {
	x := newExchange(t)
	ended := time.Now()
	for i, security := range []struct {
		kind  string
		value any
	}{
		{"futures", &model.FuturesContract{ID: 5, Ticker: "CLJ26", ContractSize: 1, ExchangeID: 1, SettlementDate: ended}},
		{"option", &model.Option{ID: 5, Ticker: "TST260601C100", StockID: 1, OptionType: "CALL", SettlementDate: ended}},
		{"forex", &model.ForexPair{ID: 5, Ticker: "EURUSD", ExchangeID: 1}},
		{"futures", &model.FuturesContract{ID: 6, Ticker: "OLD", ContractSize: 1, ExchangeID: 1, SettlementDate: ended}},
	} {
		listing := model.Listing{SecurityType: security.kind, SecurityID: 5, ExchangeID: 1, Price: testutil.Dec("10")}
		if i == 3 {
			listing.SecurityID, listing.ExpiredAt = 6, &ended
		}
		for _, row := range []any{security.value, &listing} {
			if err := x.db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		x.listing = listing
		if i < 3 {
			x.quote("ask", "10", 5)
		}
	}
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	for _, ticker := range []string{"CLJ26", "TST260601C100", "EURUSD"} {
		res, err := client.Reserve(ticker, "buy", 2)
		if err != nil {
			t.Errorf("reserve %s: %v", ticker, err)
		} else if res.Ticker != ticker || !res.TotalCost.Equal(testutil.Dec("20")) {
			t.Errorf("unexpected reservation: %+v", res)
		} else if err := client.Cancel(res.ReservationID); err != nil {
			t.Error(err)
		}
		order, err := client.PlaceOrder(protocol.OrderRequest{Ticker: ticker, Direction: "buy", OrderType: "market", Quantity: 3})
		if err != nil || order.Status != "filled" || order.Ticker != ticker {
			t.Errorf("order for %s: %+v, %v", ticker, order, err)
		}
	}
	for _, ticker := range []string{"OLD", "NONE"} {
		if _, err := client.Reserve(ticker, "buy", 1); err == nil {
			t.Errorf("%s was reserved", ticker)
		}
	}
	if got := x.status("GET", "/exchanges/1/protocol/stocks/CLJ26", "X-API-Key", x.bank.APIKey, ""); got != http.StatusNotFound {
		t.Errorf("a future among the stocks: %d", got)
	}
}
