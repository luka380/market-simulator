package protocol_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// send makes a request with one authentication header.
func (x *exchange) send(method, path, header, key, body string) (int, string) {
	x.t.Helper()
	req, err := http.NewRequest(method, x.root+path, strings.NewReader(body))
	if err != nil {
		x.t.Fatal(err)
	}
	req.Header.Set(header, key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	if err != nil {
		x.t.Fatal(err)
	}
	return res.StatusCode, string(text)
}

// status is send for tests that need only the response status code.
func (x *exchange) status(method, path, header, key, body string) int {
	x.t.Helper()
	code, _ := x.send(method, path, header, key, body)
	return code
}

func TestAdminAPINeedsTheAdminKey(t *testing.T) {
	x := newExchange(t)
	const path, body = "/api/admin/fast-mode", `{"multiplier":2}`
	for _, header := range []string{"X-API-Key", "X-Admin-Key"} {
		if got := x.status("POST", path, header, x.bank.APIKey, body); got != http.StatusUnauthorized {
			t.Errorf("bank key in %s: got %d, want 401", header, got)
		}
	}
	if got := x.status("POST", path, "X-Admin-Key", adminKey, body); got != http.StatusOK {
		t.Errorf("admin key: got %d, want 200", got)
	}
}

func TestOnlyTheOwnerCanDeactivateAnExchange(t *testing.T) {
	x := newExchange(t)
	other := testutil.Bank(t, x.db, "other")
	exch := model.ExternalExchange{Name: "Ours", BaseURL: "http://ours", Source: "bank", BankID: &x.bank.ID, ProtocolKey: "k", Active: true}
	if err := x.db.Create(&exch).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/exchanges/external/%d", exch.ID)

	if got := x.status("DELETE", path, "X-API-Key", other.APIKey, ""); got != http.StatusNotFound {
		t.Errorf("another bank got %d, want 404", got)
	}
	x.db.First(&exch, exch.ID)
	if !exch.Active {
		t.Error("another bank deactivated the exchange")
	}
	if got := x.status("DELETE", path, "X-API-Key", x.bank.APIKey, ""); got != http.StatusOK {
		t.Errorf("the owner got %d, want 200", got)
	}
	x.db.First(&exch, exch.ID)
	if exch.Active {
		t.Error("the owner could not deactivate the exchange")
	}
	if got := x.status("DELETE", fmt.Sprintf("/api/admin/exchanges/external/%d", exch.ID), "X-Admin-Key", adminKey, ""); got != http.StatusOK {
		t.Errorf("the operator got %d, want 200", got)
	}
}

func TestExternalExchangeNeedsAnHTTPAddress(t *testing.T) {
	x := newExchange(t)
	for url, want := range map[string]int{
		"file:///etc/passwd": http.StatusBadRequest,
		"bank.example":       http.StatusBadRequest,
		"http://bank:8080":   http.StatusCreated,
	} {
		body := fmt.Sprintf(`{"name":"B","base_url":%q}`, url)
		if got := x.status("POST", "/api/exchanges/register-external", "X-API-Key", x.bank.APIKey, body); got != want {
			t.Errorf("base_url %s: got %d, want %d", url, got, want)
		}
	}
	for url, want := range map[string]int{
		"http://bank/protocol/ws": http.StatusBadRequest,
		"ws://bank/protocol/ws":   http.StatusCreated,
	} {
		body := fmt.Sprintf(`{"name":"W","base_url":"https://w.example","websocket_url":%q}`, url)
		got, answer := x.send("POST", "/api/admin/exchanges/add-external", "X-Admin-Key", adminKey, body)
		if got != want || (want == http.StatusCreated && !strings.Contains(answer, url)) {
			t.Errorf("websocket_url %s: got %d %s, want %d", url, got, answer, want)
		}
	}
}

// Both transports must refuse orders that would otherwise match at any price
// or rest on the book with a nonsensical one.
func TestInvalidOrdersAreRejected(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	ws := x.dial()
	ws.login(x.bank.APIKey)

	for name, order := range map[string]string{
		"limit without a price":      `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1}`,
		"negative limit":             `{"ticker":"TST","direction":"sell","order_type":"limit","quantity":1,"limit_value":"-5"}`,
		"stop without a stop price":  `{"ticker":"TST","direction":"buy","order_type":"stop","quantity":1}`,
		"stop-limit without a limit": `{"ticker":"TST","direction":"buy","order_type":"stop_limit","quantity":1,"stop_value":"90"}`,
		"zero stop price":            `{"ticker":"TST","direction":"sell","order_type":"stop","quantity":1,"stop_value":"0"}`,
		"negative quantity":          `{"ticker":"TST","direction":"buy","order_type":"market","quantity":-1}`,
		"unknown type":               `{"ticker":"TST","direction":"buy","order_type":"iceberg","quantity":1}`,
	} {
		if got := x.status("POST", "/exchanges/1/protocol/orders", "X-Protocol-Key", x.bank.APIKey, order); got != http.StatusBadRequest {
			t.Errorf("REST, %s: got %d, want 400", name, got)
		}
		if _, code := ws.call("place_order", json.RawMessage(order)); code != "validation_error" {
			t.Errorf("WebSocket, %s: got error %q, want validation_error", name, code)
		}
	}
	var orders int64
	x.db.Model(&model.BankOrder{}).Count(&orders)
	if orders != 0 {
		t.Errorf("%d invalid orders were stored", orders)
	}
}

func TestAPIKeyIsShownOnlyAtRegistration(t *testing.T) {
	x := newExchange(t)
	code, body := x.send("POST", "/api/banks/register", "X-Admin-Key", adminKey, `{"name":"New"}`)
	var reply struct {
		Data struct {
			APIKey string `json:"api_key"`
		}
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil || code != http.StatusOK || len(reply.Data.APIKey) != 67 {
		t.Fatalf("registration: %d %s", code, body)
	}
	code, body = x.send("GET", "/api/banks/me", "X-API-Key", reply.Data.APIKey, "")
	if code != http.StatusOK || !strings.Contains(body, `"New"`) {
		t.Errorf("the new key does not work: %d %s", code, body)
	}
	if strings.Contains(body, "api_key") || strings.Contains(body, reply.Data.APIKey) {
		t.Errorf("the key or its hash is shown again: %s", body)
	}
}

func TestOnlyTheOperatorCanRegisterABank(t *testing.T) {
	x := newExchange(t)
	const path, body = "/api/banks/register", `{"name":"New"}`
	for _, try := range []struct{ header, key string }{
		{"X-Admin-Key", ""}, {"X-Admin-Key", "wrong"}, {"X-Admin-Key", x.bank.APIKey}, {"X-API-Key", x.bank.APIKey}, {"X-API-Key", adminKey},
	} {
		if got := x.status("POST", path, try.header, try.key, body); got != http.StatusUnauthorized {
			t.Errorf("%s %q: got %d, want 401", try.header, try.key, got)
		}
	}
	var banks int64
	x.db.Model(&model.Bank{}).Count(&banks)
	if banks != 1 {
		t.Errorf("%d banks exist, want only the first one", banks)
	}
	if got := x.status("POST", path, "X-Admin-Key", adminKey, body); got != http.StatusOK {
		t.Errorf("admin key: got %d, want 200", got)
	}
}

func TestCallbackURLIsChecked(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: protocol.NewHTTPClient(false), limit: 1000})
	x.quote("ask", "100", 1)
	inside := newCounterparty(t, http.StatusOK) // listens on 127.0.0.1
	ws := x.dial()
	ws.login(x.bank.APIKey)
	raw, code := ws.call("reserve", map[string]any{"ticker": "TST", "direction": "buy", "quantity": 1})
	if code != "" {
		t.Fatal(code)
	}
	var res protocol.ReserveResponse
	_ = json.Unmarshal(raw, &res)
	path := fmt.Sprintf("/exchanges/1/protocol/reserve/%d/confirm", res.ReservationID)

	const file = "file:///etc/passwd"
	if got := x.status("POST", path, "X-API-Key", x.bank.APIKey, `{"callback_url":"`+file+`"}`); got != http.StatusBadRequest {
		t.Errorf("REST: got %d, want 400", got)
	}
	if _, code := ws.call("confirm_reservation", map[string]any{"reservation_id": res.ReservationID, "callback_url": file}); code != "validation_error" {
		t.Errorf("WebSocket: got error %q, want validation_error", code)
	}

	// Without the WebSocket, the simulator would have to use the callback.
	ws.Close()
	for deadline := time.Now().Add(10 * time.Second); x.manager.HasConnections() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if got := x.status("POST", path, "X-API-Key", x.bank.APIKey, `{"callback_url":"`+inside.URL+`"}`); got != http.StatusOK {
		t.Fatalf("confirm: got %d, want 200", got)
	}
	x.waitSettlement(res.ReservationID, "settlement_failed")
	if n := inside.calls(); n != 0 {
		t.Errorf("%d requests reached a server on a loopback address", n)
	}
}

func TestRequestsAreLimitedPerBankAndAddress(t *testing.T) {
	const limit = 3
	x := newExchangeWith(t, settings{callbacks: local, limit: limit})
	other := testutil.Bank(t, x.db, "other")
	const me, stats = "/api/banks/me", "/api/admin/stats"
	exhaust := func(who, path, header, key string, want int) {
		t.Helper()
		for i := range limit {
			if got := x.status("GET", path, header, key, ""); got != want {
				t.Errorf("%s, request %d: got %d, want %d", who, i+1, got, want)
			}
		}
		if got := x.status("GET", path, header, key, ""); got != http.StatusTooManyRequests {
			t.Errorf("%s, request over the limit: got %d, want 429", who, got)
		}
	}
	exhaust("first bank", me, "X-API-Key", x.bank.APIKey, http.StatusOK)
	if got := x.status("GET", "/exchanges/1/protocol/stocks", "X-Protocol-Key", x.bank.APIKey, ""); got != http.StatusTooManyRequests {
		t.Errorf("protocol API: got %d, want 429, both APIs share the limit", got)
	}
	exhaust("second bank", me, "X-API-Key", other.APIKey, http.StatusOK)
	exhaust("address with a wrong key", me, "X-API-Key", "ms_wrong", http.StatusUnauthorized)

	// The address has used up its requests, whatever it tries next.
	for _, try := range []struct{ method, path, header, value string }{
		{"GET", me, "X-API-Key", "ms_another_guess"},
		{"GET", me, "X-Forwarded-For", "203.0.113.9"},
		{"GET", stats, "X-Admin-Key", "guess"},
		{"POST", "/api/banks/register", "X-Admin-Key", "guess"},
		{"POST", "/protocol/token/receive-stock", "X-Api-Key", ""},
		{"GET", "/exchanges/1/protocol/ws", "X-Api-Key", ""},
	} {
		if got := x.status(try.method, try.path, try.header, try.value, ""); got != http.StatusTooManyRequests {
			t.Errorf("%s with %s: got %d, want 429", try.path, try.header, got)
		}
	}
}

func TestExternalTradingSwitches(t *testing.T) {
	x := newExchange(t)
	const path = "/api/admin/agent-external-trading"
	read := func() string {
		_, body := x.send("GET", path, "X-Admin-Key", adminKey, "")
		return body
	}
	if got := read(); got != `{"data":{"buy_enabled":false,"sell_enabled":false}}` {
		t.Errorf("at the start: %s", got)
	}
	if got := x.status("POST", path, "X-Admin-Key", adminKey, `{"buy_enabled":true}`); got != http.StatusBadRequest {
		t.Errorf("only one switch: %d", got)
	}
	if got := x.status("POST", path, "X-Admin-Key", adminKey, `{"buy_enabled":true,"sell_enabled":false}`); got != http.StatusOK {
		t.Errorf("switching on: %d", got)
	}
	if got := read(); got != `{"data":{"buy_enabled":true,"sell_enabled":false}}` {
		t.Errorf("after switching on: %s", got)
	}
}
