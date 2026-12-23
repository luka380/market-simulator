package protocol_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// hookServer is a bank's server that keeps the fills it is told about. If hold
// is set, it answers only after hold is closed.
func hookServer(t *testing.T, hold chan struct{}) (url string, fills chan protocol.OrderFillWebhook) {
	fills = make(chan protocol.OrderFillWebhook, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/protocol/receive-stock" {
			return // the settlement of the fill, see order_settlement_test.go
		}
		if r.URL.Path != "/protocol/webhook/order-fill" {
			t.Errorf("call to %s", r.URL.Path)
		}
		var fill protocol.OrderFillWebhook
		if err := json.NewDecoder(r.Body).Decode(&fill); err != nil {
			t.Error(err)
		}
		fills <- fill
		if hold != nil {
			<-hold
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/protocol", fills
}

func receive[T any](t *testing.T, from <-chan T) (value T) {
	t.Helper()
	select {
	case value = <-from:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing arrived")
	}
	return value
}

func (x *exchange) order(key, direction, limit string, qty int64, callbackURL string) *protocol.OrderResponse {
	x.t.Helper()
	price := testutil.Dec(limit)
	order, err := protocol.NewClient(local, x.url, key).PlaceOrder(protocol.OrderRequest{
		Ticker: "TST", Direction: direction, OrderType: "limit", Quantity: qty, LimitValue: &price, CallbackURL: callbackURL,
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return order
}

func TestEveryFillIsSentToTheCallbackAddress(t *testing.T) {
	x := newExchange(t)
	url, fills := hookServer(t, nil)
	x.quote("ask", "100", 3)
	x.quote("ask", "101", 2)
	order := x.order(x.bank.APIKey, "buy", "101", 6, url) // meets two sellers at once
	x.quote("ask", "101", 1)                              // and the third one later

	for i, want := range []struct {
		price             string
		qty, filled, left int64
		status            string
	}{{"100", 3, 3, 3, "partial"}, {"101", 2, 5, 1, "partial"}, {"101", 1, 6, 0, "filled"}} {
		got := receive(t, fills)
		if got.OrderID != order.OrderID || got.Fill.Quantity != want.qty || got.FilledQuantity != want.filled ||
			got.RemainingQuantity != want.left || got.OrderStatus != want.status {
			t.Errorf("message %d = %+v, want %+v", i, got, want)
		}
		testutil.WantDecimal(t, "price", got.Fill.Price, want.price)
	}
	if len(fills) != 0 {
		t.Errorf("%d more messages than fills", len(fills))
	}
}

func TestASlowBankDelaysNeitherTradingNorOtherBanks(t *testing.T) {
	x := newExchange(t)
	hold := make(chan struct{})
	slowURL, slow := hookServer(t, hold)
	defer close(hold)
	url, fills := hookServer(t, nil)
	other := testutil.Bank(t, x.db, "other")

	x.quote("ask", "100", 1)
	x.order(x.bank.APIKey, "buy", "100", 1, slowURL)
	receive(t, slow) // it hangs from now on
	x.quote("ask", "100", 1)
	order := x.order(other.APIKey, "buy", "100", 1, url)
	if order.Status != "filled" {
		t.Errorf("order = %s, want filled", order.Status)
	}
	if got := receive(t, fills); got.OrderID != order.OrderID {
		t.Errorf("fill of order %d, want %d", got.OrderID, order.OrderID)
	}
}

// observed reports the result of every call that a client makes.
type observed struct {
	next    http.RoundTripper
	results chan error
}

func (o observed) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := o.next.RoundTrip(r)
	o.results <- err
	return resp, err
}

func TestFillsAreNotSentToInternalAddresses(t *testing.T) {
	client := protocol.NewHTTPClient(false)
	watch := observed{client.Transport, make(chan error, 10)}
	client.Transport = watch
	x := newExchangeWith(t, settings{callbacks: client, limit: 1000})
	url, fills := hookServer(t, nil) // on this machine, which is not public

	x.quote("ask", "100", 1)
	order := x.order(x.bank.APIKey, "buy", "100", 1, url)
	for range 2 { // the fill and the delivery
		if err := receive(t, watch.results); !errors.Is(err, protocol.ErrAddressNotAllowed) {
			t.Errorf("call ended with %v, want %v", err, protocol.ErrAddressNotAllowed)
		}
	}
	x.waitOrder(order.OrderID, "cancelled", 0) // it cannot be settled
	if len(fills) != 0 {
		t.Error("the internal address was called")
	}

	price := testutil.Dec("100")
	for _, bad := range []string{"file:///etc/passwd", "not a url"} {
		if _, err := protocol.NewClient(local, x.url, x.bank.APIKey).PlaceOrder(protocol.OrderRequest{
			Ticker: "TST", Direction: "buy", OrderType: "limit", Quantity: 1, LimitValue: &price, CallbackURL: bad,
		}); err == nil {
			t.Errorf("callback_url %q was accepted", bad)
		}
	}
}

func TestBanksLearnHowTheirOrdersEnd(t *testing.T) {
	x := newExchange(t)
	c := x.dial()
	c.login(x.bank.APIKey)
	type status struct {
		OrderID           uint64 `json:"order_id"`
		Status            string
		FilledQuantity    int64 `json:"filled_quantity"`
		RemainingQuantity int64 `json:"remaining_quantity"`
	}
	var got status

	filled := x.order(x.bank.APIKey, "buy", "100", 5, "")
	x.quote("ask", "100", 2)
	x.quote("ask", "100", 3)
	c.event("order_status", &got)
	if want := (status{filled.OrderID, "filled", 5, 0}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	cancelled := x.order(x.bank.APIKey, "buy", "100", 5, "")
	x.quote("ask", "100", 2)
	if err := protocol.NewClient(local, x.url, x.bank.APIKey).CancelOrder(cancelled.OrderID); err != nil {
		t.Fatal(err)
	}
	c.event("order_status", &got)
	if want := (status{cancelled.OrderID, "cancelled", 2, 3}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestBankLearnsThatItsReservationExpired(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	stranger, c := x.dial(), x.dial()
	stranger.login(testutil.Bank(t, x.db, "stranger").APIKey)
	c.login(x.bank.APIKey)
	res, err := protocol.NewClient(local, x.url, x.bank.APIKey).Reserve("TST", "buy", 5)
	if err != nil {
		t.Fatal(err)
	}
	x.db.Exec("UPDATE reservations SET expires_at = ?", time.Now().Add(-time.Second))
	if err := x.market.ExpireReservations(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		ReservationID uint64 `json:"reservation_id"`
		Status        string
	}
	c.event("reservation_expired", &got)
	if got.ReservationID != res.ReservationID || got.Status != "expired" {
		t.Errorf("got %+v", got)
	}
	stranger.call("list_stocks", nil)
	if len(stranger.events) != 0 {
		t.Errorf("another bank received %s", stranger.events)
	}
}

func TestSettlementProgressIsReported(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 1)
	c := x.dial()
	c.login(x.bank.APIKey)
	res := x.confirm("buy", 1, "http://unused.invalid")
	next := func(want string) {
		t.Helper()
		var got struct {
			ReservationID uint64 `json:"reservation_id"`
			Status        string
		}
		c.event("settlement_update", &got)
		if got.ReservationID != res.ReservationID || got.Status != want {
			t.Errorf("got %+v, want %s of reservation %d", got, want, res.ReservationID)
		}
	}
	next("confirming")
	next("stock_delivered")
	if err := x.pay(res); err != nil {
		t.Fatal(err)
	}
	next("settled")
}

// A client that applies every orderbook_update to the book it loaded has the
// same book as one that loads it again.
func TestOrderBookUpdatesDescribeTheBook(t *testing.T) {
	x := newExchange(t)
	c := x.dial()
	c.login(x.bank.APIKey)
	c.call("subscribe", map[string]any{"channels": []string{"orderbook_update"}, "tickers": []string{"TST"}})

	type update struct {
		Side   string
		Price  string
		Total  int64 `json:"total_quantity"`
		Action string
	}
	next := func(want ...update) {
		t.Helper()
		for _, w := range want {
			var got update
			c.event("orderbook_update", &got)
			if got != w {
				t.Errorf("got %+v, want %+v", got, w)
			}
		}
	}
	client := protocol.NewClient(local, x.url, x.bank.APIKey)

	x.quote("ask", "101", 5)
	next(update{Side: "ask", Price: "101", Total: 5, Action: "add"})
	x.quote("ask", "101", 3)
	next(update{Side: "ask", Price: "101", Total: 8, Action: "update"})
	res, err := client.Reserve("TST", "buy", 2) // hides the whole first order
	if err != nil {
		t.Fatal(err)
	}
	next(update{Side: "ask", Price: "101", Total: 3, Action: "update"})
	if err := client.Cancel(res.ReservationID); err != nil {
		t.Fatal(err)
	}
	next(update{Side: "ask", Price: "101", Total: 8, Action: "update"})
	order := x.order(x.bank.APIKey, "buy", "101", 10, "") // takes all, 2 remain as a bid
	next(update{Side: "ask", Price: "101", Total: 0, Action: "remove"}, update{Side: "bid", Price: "101", Total: 2, Action: "add"})
	if err := client.CancelOrder(order.OrderID); err != nil {
		t.Fatal(err)
	}
	next(update{Side: "bid", Price: "101", Total: 0, Action: "remove"})

	var book protocol.OrderBookResponse
	raw, code := c.call("get_orderbook", map[string]any{"listing_id": x.listing.ID})
	if err := json.Unmarshal(raw, &book); code != "" || err != nil || len(book.Bids)+len(book.Asks) != 0 {
		t.Errorf("book = %s %s, want it empty", raw, code)
	}
	for _, event := range c.events {
		if strings.Contains(string(event), "orderbook_update") {
			t.Errorf("unexpected event: %s", event)
		}
	}
}

// Both transports use the same code, so that they cannot drift apart again.
func TestRESTAndWebSocketGiveTheSameAnswers(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 1)
	x.quote("ask", "103", 2)
	x.quote("bid", "98", 4)
	c := x.dial()
	c.login(x.bank.APIKey)
	compare := func(path, method string, params map[string]any) (answer map[string]any) {
		t.Helper()
		_, body := x.send("GET", path, "X-API-Key", x.bank.APIKey, "")
		var rest struct {
			Data  any
			Error struct{ Code string }
		}
		_ = json.Unmarshal([]byte(body), &rest)
		raw, code := c.call(method, params)
		var ws any
		_ = json.Unmarshal(raw, &ws)
		if code != rest.Error.Code || !reflect.DeepEqual(ws, rest.Data) {
			t.Errorf("%s:\nREST      %s\nWebSocket %s %s", method, body, raw, code)
		}
		answer, _ = ws.(map[string]any)
		return answer
	}
	const base = "/exchanges/1/protocol"
	book := compare(base+"/listings/1/orderbook?depth=1", "get_orderbook", map[string]any{"listing_id": 1, "depth": 1})
	if book["market_price"] != "99" || book["spread"] != "2" || len(book["asks"].([]any)) != 1 {
		t.Errorf("unexpected book: %v", book)
	}
	compare(base+"/listings/77/orderbook", "get_orderbook", map[string]any{"listing_id": 77})
	compare(base+"/stocks/TST", "get_stock", map[string]any{"ticker": "TST"})
	compare(base+"/stocks/NONE", "get_stock", map[string]any{"ticker": "NONE"})
	compare(base+"/stocks?sector=Technology", "list_stocks", map[string]any{"sector": "Technology"})
	compare(base+"/stocks?sector=Energy", "list_stocks", map[string]any{"sector": "Energy"})

	res, err := protocol.NewClient(local, x.url, x.bank.APIKey).Reserve("TST", "buy", 3)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WantDecimal(t, "average price", res.Price, "102")
	testutil.WantDecimal(t, "total cost", res.TotalCost, "306")
	compare(base+"/reserve/1", "get_reservation", map[string]any{"reservation_id": 1})
}

func TestRefusalsNameTheirReason(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 2)
	const base = "/exchanges/1/protocol"
	post := func(path, body string) (int, string) {
		t.Helper()
		status, text := x.send("POST", base+path, "X-API-Key", x.bank.APIKey, body)
		var answer struct{ Error struct{ Code string } }
		_ = json.Unmarshal([]byte(text), &answer)
		return status, answer.Error.Code
	}
	if status, code := post("/reserve", `{"ticker":"TST","direction":"buy","quantity":3}`); status != http.StatusConflict || code != "insufficient_quantity" {
		t.Errorf("too large reservation: %d %s", status, code)
	}
	if status, _ := post("/reserve", `{"ticker":"TST","direction":"buy","quantity":2}`); status != http.StatusOK {
		t.Fatalf("reservation: %d", status)
	}
	x.db.Exec("UPDATE reservations SET expires_at = ?", time.Now().Add(-time.Second))
	if status, code := post("/reserve/1/confirm", `{"callback_url":"http://client.invalid"}`); status != http.StatusGone || code != "reservation_expired" {
		t.Errorf("late confirmation: %d %s", status, code)
	}
}

func TestStocksCanBeReadInPages(t *testing.T) {
	x := newExchange(t)
	for _, id := range []uint64{2, 3} { // two more stocks on the first exchange
		testutil.Listing(t, x.db, "TST"+string(rune('0'+id)), "50")
		x.db.Exec("UPDATE listings SET exchange_id = 1 WHERE id = ?", id)
	}
	for query, want := range map[string][]string{
		"":                      {"TST", "TST2", "TST3"},
		"?page=1&per_page=2":    {"TST", "TST2"},
		"?page=2&per_page=2":    {"TST3"},
		"?page=9&per_page=2":    {},
		"?page=1&sector=Energy": {},
	} {
		_, body := x.send("GET", "/exchanges/1/protocol/stocks"+query, "X-API-Key", x.bank.APIKey, "")
		var answer struct {
			Data       []protocol.ProtocolStock
			Pagination *struct{ Total int }
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatal(err)
		}
		tickers := []string{}
		for _, stock := range answer.Data {
			tickers = append(tickers, stock.Ticker)
		}
		if !reflect.DeepEqual(tickers, want) || (answer.Pagination != nil) != (query != "") {
			t.Errorf("%q: %s", query, body)
		}
	}
}

func TestCancellingAnOrderReportsWhatWasLeft(t *testing.T) {
	x := newExchange(t)
	order := x.order(x.bank.APIKey, "buy", "100", 5, "")
	x.quote("ask", "100", 2)
	_, body := x.send("DELETE", fmt.Sprintf("/exchanges/1/protocol/orders/%d", order.OrderID), "X-API-Key", x.bank.APIKey, "")
	if want := `{"data":{"status":"cancelled","filled_quantity":2,"remaining_cancelled":3}}`; body != want {
		t.Errorf("got %s, want %s", body, want)
	}
}
