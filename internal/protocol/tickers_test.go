package protocol_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

func TestCurrencyPairsAreFoundWithAndWithoutSlash(t *testing.T) {
	x := newExchange(t)
	for _, row := range []any{
		&model.ForexPair{ID: 5, Ticker: "EUR/USD", BaseCurrency: "EUR", QuoteCurrency: "USD", ExchangeID: 1},
		&model.Listing{SecurityType: "forex", SecurityID: 5, ExchangeID: 1, Price: testutil.Dec("1.08")},
	} {
		if err := x.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for ticker, want := range map[string]int{"EURUSD": 200, "eurusd": 200, "EUR%2FUSD": 200, "EURUSDX": 404, "EUR": 404} {
		code, body := x.send("GET", "/api/market/forex/"+ticker, "X-API-Key", x.bank.APIKey, "")
		if code != want || (want == 200 && !strings.Contains(body, `"ticker":"EUR/USD"`)) {
			t.Errorf("%s: %d %s, want %d", ticker, code, body, want)
		}
	}
	for _, ticker := range []string{"EURUSD", "EUR/USD"} {
		code, order := x.place(x.bank.APIKey, fmt.Sprintf(`{"ticker":%q,"direction":"buy","order_type":"limit","quantity":1,"limit_value":"1"}`, ticker))
		if code != http.StatusCreated || order.Ticker != "EUR/USD" {
			t.Errorf("order for %s: %d %+v", ticker, code, order)
		}
	}
}
