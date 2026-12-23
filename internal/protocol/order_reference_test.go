package protocol_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

func TestRepeatedOrderIsPlacedOnce(t *testing.T) {
	x := newExchange(t)
	const order = `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":%d,"limit_value":"90","client_reference":"pay-1"}`
	var answers sync.Map
	var clients sync.WaitGroup
	for range 8 { // the retry can overlap with the first attempt
		clients.Go(func() {
			code, placed := x.place(x.bank.APIKey, fmt.Sprintf(order, 5))
			if code != http.StatusCreated && code != http.StatusOK {
				t.Errorf("status %d", code)
			}
			if placed.ClientReference != "pay-1" || placed.Status != "active" {
				t.Errorf("unexpected order: %+v", placed)
			}
			answers.Store(placed.OrderID, true)
		})
	}
	clients.Wait()
	n := 0
	answers.Range(func(any, any) bool { n++; return true })
	if b := x.book(); n != 1 || len(b.Bids) != 1 || b.Bids[0].TotalQuantity != 5 {
		t.Errorf("%d orders, book %+v", n, b)
	}
	if code, body := x.send("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, fmt.Sprintf(order, 6)); code != http.StatusConflict || !strings.Contains(body, "reference_conflict") {
		t.Errorf("another order with the same reference: %d %s", code, body)
	}
	other := testutil.Bank(t, x.db, "other").APIKey
	if code, placed := x.place(other, fmt.Sprintf(order, 6)); code != http.StatusCreated || placed.Quantity != 6 {
		t.Errorf("the reference of another bank: %d %+v", code, placed)
	}
	// The answer stays the same when the contract behind the ticker has expired.
	if err := x.db.Model(&model.Listing{}).Where("id = ?", x.listing.ID).UpdateColumn("expired_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	if code, placed := x.place(x.bank.APIKey, fmt.Sprintf(order, 5)); code != http.StatusOK || placed.Quantity != 5 {
		t.Errorf("after the end of the contract: %d %+v", code, placed)
	}
	if code := x.status("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, fmt.Sprintf(order, 6)); code != http.StatusNotFound {
		t.Errorf("another order after the end of the contract: %d", code)
	}
	x.db.Model(&model.Listing{}).Where("id = ?", x.listing.ID).UpdateColumn("expired_at", nil)
	long := strings.Replace(fmt.Sprintf(order, 5), "pay-1", strings.Repeat("x", 65), 1)
	if got := x.status("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, long); got != http.StatusBadRequest {
		t.Errorf("a reference of 65 characters: %d", got)
	}
	c := x.dial()
	c.login(x.bank.APIKey)
	raw, _ := c.call("place_order", json.RawMessage(fmt.Sprintf(order, 5)))
	var placed protocol.OrderResponse
	if err := json.Unmarshal(raw, &placed); err != nil {
		t.Fatal(err)
	}
	if _, known := answers.Load(placed.OrderID); !known {
		t.Errorf("over WebSocket it became order %d", placed.OrderID)
	}
}

func TestOrderThatFailedCanBeRepeated(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	failOnce(t, x.db)
	const order = `{"ticker":"TST","direction":"buy","order_type":"market","quantity":5,"client_reference":"a"}`
	if got := x.status("POST", "/exchanges/1/protocol/orders", "X-API-Key", x.bank.APIKey, order); got < 400 {
		t.Fatalf("the first attempt: %d", got)
	}
	if code, placed := x.place(x.bank.APIKey, order); code != http.StatusCreated || placed.Status != "filled" {
		t.Errorf("the second attempt: %d %+v", code, placed)
	}
}

func TestBankListsItsOrders(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 3)
	stranger := testutil.Bank(t, x.db, "stranger").APIKey
	x.place(stranger, `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":1,"limit_value":"10"}`)
	for i := range 3 {
		x.place(x.bank.APIKey, fmt.Sprintf(`{"ticker":"TST","direction":"buy","order_type":"limit","quantity":%d,"limit_value":"50","client_reference":"r%d"}`, i+1, i))
	}
	x.place(x.bank.APIKey, `{"ticker":"TST","direction":"buy","order_type":"market","quantity":3}`)
	type answer struct {
		Data       []protocol.OrderResponse
		Pagination struct{ Total int }
	}
	for query, want := range map[string][]int64{ // quantities, newest first
		"":                             {3, 3, 2, 1},
		"?status=active":               {3, 2, 1},
		"?status=filled":               {3},
		"?client_reference=r1":         {2},
		"?client_reference=none":       {},
		"?per_page=2&page=2":           {2, 1},
		"?status=active&per_page=1":    {3},
		"?status=cancelled&per_page=1": {},
	} {
		code, body := x.send("GET", "/exchanges/1/protocol/orders"+query, "X-API-Key", x.bank.APIKey, "")
		var a answer
		if err := json.Unmarshal([]byte(body), &a); err != nil || code != http.StatusOK || a.Data == nil {
			t.Fatalf("%s: %d %s", query, code, body)
		}
		got := []int64{}
		for _, o := range a.Data {
			got = append(got, o.Quantity)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: got %v, want %v", query, got, want)
		}
		if query == "?status=filled" && (len(a.Data[0].Fills) != 1 || a.Data[0].Ticker != "TST" || a.Data[0].TotalFilledCost != "300.00") {
			t.Errorf("the filled order: %+v", a.Data[0])
		}
		if query == "?per_page=2&page=2" && a.Pagination.Total != 4 {
			t.Errorf("total %d, want 4", a.Pagination.Total)
		}
	}
	if got := x.status("GET", "/exchanges/1/protocol/orders?status=lost", "X-API-Key", x.bank.APIKey, ""); got != http.StatusBadRequest {
		t.Errorf("unknown status: %d", got)
	}
	if _, body := x.send("GET", "/exchanges/2/protocol/orders", "X-API-Key", x.bank.APIKey, ""); !strings.Contains(body, `"data":[]`) {
		t.Errorf("another exchange: %s", body)
	}
	c := x.dial()
	c.login(x.bank.APIKey)
	raw, code := c.call("list_orders", json.RawMessage(`{"status":"active","per_page":2}`))
	var orders []protocol.OrderResponse
	if err := json.Unmarshal(raw, &orders); err != nil || code != "" || len(orders) != 2 {
		t.Errorf("over WebSocket: %s %s", raw, code)
	}
}
