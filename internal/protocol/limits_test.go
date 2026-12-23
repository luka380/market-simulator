package protocol_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/market-simulator/internal/testutil"
)

func TestOrdersBeyondTheLimitsAreRefused(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	ws := x.dial()
	ws.login(x.bank.APIKey)
	const order = `{"ticker":"TST","direction":"buy","order_type":%q,"quantity":%s,"limit_value":%q,"stop_value":%q}`
	for name, body := range map[string]string{
		"price":                    fmt.Sprintf(order, "limit", "1", "1000000.00000001", "1"),
		"price of the audit":       fmt.Sprintf(order, "limit", "1000000", "9999999999", "1"),
		"stop price":               fmt.Sprintf(order, "stop", "1", "1", "1000001"),
		"price that rounds to 0":   fmt.Sprintf(order, "limit", "1", "0.000000001", "1"),
		"price with huge exponent": fmt.Sprintf(order, "limit", "1", "1e999999999", "1"),
		"price with tiny exponent": fmt.Sprintf(order, "limit", "1", "1e-999999999", "1"),
		"stop with huge exponent":  fmt.Sprintf(order, "stop", "1", "1", "1e999999999"),
		"quantity":                 fmt.Sprintf(order, "limit", "1000001", "1", "1"),
		"greatest number":          fmt.Sprintf(order, "limit", "9223372036854775807", "1", "1"),
		"market quantity":          fmt.Sprintf(order, "market", "1000001", "1", "1"),
		"value":                    fmt.Sprintf(order, "limit", "1000000", "1000.01", "1"),
		"stop-limit value":         fmt.Sprintf(order, "stop_limit", "1000000", "1000.01", "1"),
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if got := x.status("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, body); got != http.StatusBadRequest {
				t.Errorf("REST, %s: got %d, want 400", name, got)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no answer", name)
		}
		if _, code := ws.call("place_order", json.RawMessage(body)); code != "validation_error" {
			t.Errorf("WebSocket, %s: got %q, want validation_error", name, code)
		}
	}
	if got := x.status("POST", "/exchanges/1/protocol/reserve", "X-API-Key", x.bank.APIKey,
		`{"ticker":"TST","direction":"buy","quantity":1000001}`); got != http.StatusBadRequest {
		t.Errorf("reservation: got %d, want 400", got)
	}
}

// What is accepted at the limits must leave the market working for others.
func TestLargestOrdersDoNotFreezeAListing(t *testing.T) {
	x := newExchange(t)
	seller := testutil.Bank(t, x.db, "seller").APIKey
	for _, order := range []string{
		`{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1000,"limit_value":"1000000"}`,
		`{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1000000,"limit_value":"1000"}`,
		`{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1000000,"limit_value":"1000"}`,
	} {
		if code, _ := x.place(x.bank.APIKey, order); code != http.StatusCreated {
			t.Fatalf("%s: %d", order, code)
		}
	}
	if b := x.book(); len(b.Bids) != 2 || b.Bids[1].TotalQuantity != 2_000_000 {
		t.Errorf("unexpected book: %+v", b)
	}
	// The whole book in one reservation: its total is above that of any order.
	code, body := x.send("POST", "/exchanges/1/protocol/reserve", "X-API-Key", seller, `{"ticker":"TST","direction":"sell","quantity":1000000}`)
	if code != http.StatusOK || !strings.Contains(body, `"total_cost":"1999000000"`) {
		t.Fatalf("reservation: %d %s", code, body)
	}
	if got := x.status("POST", "/exchanges/1/protocol/reserve/1/cancel", "X-API-Key", seller, ""); got != http.StatusOK {
		t.Errorf("cancel: %d", got)
	}
	x.quote("ask", "100", 2)
	code, order := x.place(seller, `{"ticker":"TST","direction":"sell","order_type":"market","quantity":1000}`)
	if code != http.StatusCreated || order.Status != "filled" || order.TotalFilledCost != "998002000.00" {
		t.Errorf("sale: %d %+v", code, order)
	}
	x.book()
}
