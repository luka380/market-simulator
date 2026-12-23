package protocol_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// wsConn is a raw client, so the tests check the wire format itself.
type wsConn struct {
	t *testing.T
	*websocket.Conn
	id     uint64
	events []json.RawMessage
}

func (x *exchange) dial() *wsConn {
	x.t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(x.url, "http")+"/ws", nil)
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	return &wsConn{t: x.t, Conn: conn}
}

// call sends a request and returns its reply, keeping events that arrive first.
func (c *wsConn) call(method string, params any) (result json.RawMessage, errCode string) {
	c.t.Helper()
	c.id++
	if err := c.WriteJSON(map[string]any{"id": c.id, "method": method, "params": params}); err != nil {
		c.t.Fatal(err)
	}
	for {
		_, msg, err := c.ReadMessage()
		if err != nil {
			c.t.Fatalf("%s: %v", method, err)
		}
		var reply struct {
			ID     uint64
			Result json.RawMessage
			Error  *protocol.WSError
			Event  string
		}
		_ = json.Unmarshal(msg, &reply)
		if reply.Event != "" {
			c.events = append(c.events, msg)
			continue
		}
		if reply.ID != c.id {
			c.t.Fatalf("reply to request %d, want %d", reply.ID, c.id)
		}
		if reply.Error != nil {
			return nil, reply.Error.Code
		}
		return reply.Result, ""
	}
}

// event waits for the named event and decodes its payload.
func (c *wsConn) event(name string, into any) {
	c.t.Helper()
	for {
		for i, msg := range c.events {
			var e struct {
				Event string
				Data  json.RawMessage
			}
			_ = json.Unmarshal(msg, &e)
			if e.Event == name {
				c.events = append(c.events[:i:i], c.events[i+1:]...)
				if err := json.Unmarshal(e.Data, into); err != nil {
					c.t.Fatal(err)
				}
				return
			}
		}
		_, msg, err := c.ReadMessage()
		if err != nil {
			c.t.Fatalf("waiting for %s: %v", name, err)
		}
		c.events = append(c.events, msg)
	}
}

func (c *wsConn) login(key string) {
	c.t.Helper()
	if _, code := c.call("authenticate", map[string]string{"protocol_key": key}); code != "" {
		c.t.Fatalf("authenticate: %s", code)
	}
}

func TestWebSocketRequiresAuthentication(t *testing.T) {
	x := newExchange(t)
	c := x.dial()
	if _, code := c.call("list_stocks", nil); code != "unauthorized" {
		t.Errorf("before login: error %q, want unauthorized", code)
	}
	c.login(x.bank.APIKey)
	if raw, code := c.call("list_stocks", nil); code != "" || !strings.Contains(string(raw), `"TST"`) {
		t.Errorf("after login: %s %s", raw, code)
	}
	if _, code := c.call("authenticate", map[string]string{"protocol_key": x.bank.APIKey}); code == "" {
		t.Error("a second login on one connection was accepted")
	}
}

type tradeEvent struct {
	Ticker   string
	Price    string
	Quantity int64
}

func TestSubscribersSeeTradesAndBanksSeeTheirFills(t *testing.T) {
	x := newExchange(t)
	c := x.dial()
	c.login(x.bank.APIKey)
	c.call("subscribe", map[string]any{"channels": []string{"trade", "price_update"}, "tickers": []string{"TST"}})
	raw, code := c.call("place_order", map[string]any{"ticker": "TST", "direction": "buy", "order_type": "limit", "quantity": 5, "limit_value": "102"})
	if code != "" {
		t.Fatal(code)
	}
	var order protocol.OrderResponse
	_ = json.Unmarshal(raw, &order)

	x.quote("ask", "102", 3)

	var trade, price tradeEvent
	c.event("trade", &trade)
	c.event("price_update", &price)
	if trade != (tradeEvent{"TST", "102", 3}) || price.Price != "102" {
		t.Errorf("trade %+v, price %+v", trade, price)
	}
	var fill struct {
		OrderID           uint64 `json:"order_id"`
		OrderStatus       string `json:"order_status"`
		RemainingQuantity int64  `json:"remaining_quantity"`
	}
	c.event("order_fill", &fill)
	if fill.OrderID != order.OrderID || fill.OrderStatus != "partial" || fill.RemainingQuantity != 2 {
		t.Errorf("unexpected fill: %+v", fill)
	}

	moved := x.listing
	moved.Price = testutil.Dec("103.5") // the book changed, nothing was traded
	if err := x.engine.SetPrices([]model.Listing{moved}); err != nil {
		t.Fatal(err)
	}
	c.event("price_update", &price)
	if price.Price != "103.5" || price.Ticker != "TST" {
		t.Errorf("price without a trade: %+v", price)
	}

	c.call("unsubscribe", map[string]any{"channels": []string{"trade", "price_update"}, "tickers": []string{"TST"}})
	x.quote("ask", "102", 1)
	c.event("order_fill", &fill) // still sent: fills need no subscription
	c.call("get_stock", map[string]string{"ticker": "TST"})
	for _, msg := range c.events {
		if strings.Contains(string(msg), `"trade"`) {
			t.Errorf("event after unsubscribing: %s", msg)
		}
	}
}

func TestSettlementOverWebSocket(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 2)
	c := x.dial()
	c.login(x.bank.APIKey)
	raw, code := c.call("reserve", map[string]any{"ticker": "TST", "direction": "buy", "quantity": 2})
	if code != "" {
		t.Fatal(code)
	}
	var res protocol.ReserveResponse
	_ = json.Unmarshal(raw, &res)
	if _, code = c.call("confirm_reservation", map[string]any{"reservation_id": res.ReservationID}); code != "" {
		t.Fatal(code)
	}
	var delivery protocol.ReceiveStockRequest
	c.event("receive_stock", &delivery)
	if _, code = c.call("receive_payment", map[string]any{
		"reservation_id": delivery.ReservationID, "amount": delivery.TotalCost, "currency": "USD", "type": "payment",
	}); code != "" {
		t.Fatal(code)
	}
	x.waitSettlement(res.ReservationID, "settled")
}

// A client may disconnect while the simulation is broadcasting to it.
func TestSendingToAClosedConnectionIsSafe(t *testing.T) {
	manager := protocol.NewWSManager()
	var wg sync.WaitGroup
	for range 50 {
		conn := protocol.NewWSConnection(nil, 1)
		conn.Subscribe([]string{"trade"}, []string{"*"})
		manager.Register(conn)
		wg.Go(func() {
			for range 20 {
				manager.BroadcastToExchange(1, protocol.WSEvent{Event: "trade"}, "TST")
			}
		})
		wg.Go(func() {
			manager.Unregister(conn)
			conn.Close()
			conn.Send([]byte("late"))
			conn.Close()
		})
	}
	wg.Wait()
	if manager.HasConnections() {
		t.Error("connections remain registered")
	}
}

func TestWSClientRoundTripAndClose(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 1)
	url := "ws" + strings.TrimPrefix(x.url, "http") + "/ws"
	client, err := protocol.NewWSClient(protocol.NewWSDialer(true), url, x.bank.APIKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	stocks, err := client.ListStocks()
	if err != nil || len(stocks) != 1 {
		t.Fatalf("stocks = %+v, err %v", stocks, err)
	}
	res, err := client.Reserve("TST", "buy", 1)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WantDecimal(t, "total cost", res.TotalCost, "100")
	if err := client.Cancel(res.ReservationID); err != nil {
		t.Fatal(err)
	}
	client.Close()
	client.Close()
	if _, err := client.ListStocks(); err == nil {
		t.Error("a request on a closed client succeeded")
	}
}
