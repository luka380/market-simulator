package protocol_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// PostgreSQL cannot store a zero byte or text that is not UTF-8. Both are the
// client's mistake, wherever they appear.
func TestTextThatCannotBeStoredIsRefused(t *testing.T) {
	x := newExchange(t)
	const orders = "/exchanges/1/protocol/orders"
	for _, r := range []struct{ method, path, body string }{
		{"POST", orders, `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1,"limit_value":"90","client_reference":"a\u0000b"}`},
		{"POST", orders, `{"ticker":"T\u0000","direction":"buy","order_type":"limit","quantity":1,"limit_value":"90"}`},
		{"POST", "/exchanges/1/protocol/reserve", `{"ticker":"T\u0000","direction":"buy","quantity":1}`},
		{"POST", "/api/exchanges/register-external", `{"name":"a\\\u0000","base_url":"https://bank.example"}`},
		{"GET", orders + "?client_reference=a%00b", ""},
		{"GET", orders + "?client_reference=%ff", ""},
		{"GET", "/exchanges/1/protocol/stocks/T%00", ""},
		{"GET", "/api/market/stocks?search=%00", ""},
		{"GET", "/api/market/stocks/%ff", ""},
		{"GET", "/api/market/forex/EUR%2F%00", ""},
	} {
		code, body := x.send(r.method, r.path, "X-API-Key", x.bank.APIKey, r.body)
		if code != http.StatusBadRequest || !strings.Contains(body, "validation_error") {
			t.Errorf("%s %s %s: %d %s", r.method, r.path, r.body, code, body)
		}
	}
	for _, path := range []string{"/api/banks/register", "/api/admin/exchanges/add-external"} {
		if code := x.status("POST", path, "X-Admin-Key", adminKey, `{"name":"a\u0000","base_url":"https://bank.example"}`); code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, code)
		}
	}
	c := x.dial()
	c.login(x.bank.APIKey)
	for method, params := range map[string]string{
		"place_order": `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1,"limit_value":"90","client_reference":"\u0000"}`,
		"list_orders": `{"client_reference":"\u0000"}`,
		"list_stocks": `{"sector":"\u0000"}`,
		"get_stock":   `{"ticker":"\u0000"}`,
	} {
		if _, code := c.call(method, json.RawMessage(params)); code != "validation_error" {
			t.Errorf("%s: %q", method, code)
		}
	}
	// A backslash before the letters is only text.
	if code, order := x.place(x.bank.APIKey, `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1,"limit_value":"90","client_reference":"\\u0000"}`); code != http.StatusCreated || order.ClientReference != `\u0000` {
		t.Errorf("text with a backslash: %d %+v", code, order)
	}
}

func TestClientReferenceIsCountedInCharacters(t *testing.T) {
	x := newExchange(t)
	for _, letter := range []string{"x", "š", "漢", "😀"} {
		for length, want := range map[int]int{64: http.StatusCreated, 65: http.StatusBadRequest} {
			reference := strings.Repeat(letter, length)
			body := fmt.Sprintf(`{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1,"limit_value":"90","client_reference":%q}`, reference)
			if code := x.status("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, body); code != want {
				t.Errorf("%d times %s: %d, want %d", length, letter, code, want)
			}
		}
	}
	if _, body := x.send("GET", "/exchanges/1/protocol/orders?client_reference="+strings.Repeat("%C5%A1", 64), "X-API-Key", x.bank.APIKey, ""); !strings.Contains(body, `"total":1`) {
		t.Errorf("the order with 64 times š: %s", body)
	}
}
