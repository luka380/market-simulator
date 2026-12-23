package protocol_test

import (
	"encoding/json"
	"testing"
)

func TestWrongWebSocketKeyIsAnswered(t *testing.T) {
	x := newExchange(t)
	for range 20 {
		c := x.dial()
		if _, code := c.call("authenticate", map[string]string{"protocol_key": "ms_wrong"}); code != "unauthorized" {
			t.Fatalf("got %q, want unauthorized", code)
		}
		if _, _, err := c.ReadMessage(); err == nil {
			t.Fatal("the connection stayed open")
		}
	}
}

func TestSubscriptionsAreChecked(t *testing.T) {
	x := newExchange(t)
	c := x.dial()
	c.login(x.bank.APIKey)
	for _, method := range []string{"subscribe", "unsubscribe"} {
		for name, params := range map[string]string{
			"unknown channel":     `{"channels":["trade","prices"],"tickers":["*"]}`,
			"no channel":          `{"channels":[],"tickers":["*"]}`,
			"no ticker":           `{"channels":["trade"]}`,
			"channel without use": `{"channels":["order_fill"],"tickers":["*"]}`,
		} {
			if _, code := c.call(method, json.RawMessage(params)); code != "validation_error" {
				t.Errorf("%s, %s: got %q, want validation_error", method, name, code)
			}
		}
	}
	if _, code := c.call("subscribe", json.RawMessage(`{"channels":["trade"],"tickers":["TST","NONE"]}`)); code != "not_found" {
		t.Errorf("unknown ticker: got %q, want not_found", code)
	}
	if _, code := c.call("subscribe", json.RawMessage(`{"channels":["trade","price_update","orderbook_update"],"tickers":["TST"]}`)); code != "" {
		t.Errorf("valid subscription: %q", code)
	}
}
