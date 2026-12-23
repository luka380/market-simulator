package protocol_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// refuser is a client's server that refuses every delivery, and reversals until
// it is told to accept them.
type refuser struct {
	url       string
	accept    atomic.Bool
	reversals chan protocol.ReceiveStockRequest
}

func newRefuser(t *testing.T) *refuser {
	r := &refuser{reversals: make(chan protocol.ReceiveStockRequest, 100)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var message protocol.ReceiveStockRequest
		if err := json.NewDecoder(req.Body).Decode(&message); err != nil {
			t.Error(err)
		}
		if message.Type != "reversal" || !r.accept.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if message.Type == "reversal" {
			r.reversals <- message
		}
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

// waitReversal polls until an attempt has ended with this status and number.
func (x *exchange) waitReversal(reservationID uint64, status string, attempts int) model.ProtocolSettlement {
	x.t.Helper()
	var s model.ProtocolSettlement
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		s = model.ProtocolSettlement{}
		x.db.Where("reservation_id = ?", reservationID).Limit(1).Find(&s)
		if s.ReversalStatus == status && s.ReversalAttempts == attempts {
			return s
		}
	}
	x.t.Fatalf("reversal is %q after %d attempts, want %q after %d", s.ReversalStatus, s.ReversalAttempts, status, attempts)
	return s
}

// retry lets the waiting time pass and starts several attempts at once.
func (x *exchange) retry() {
	x.t.Helper()
	x.db.Exec("UPDATE protocol_settlements SET next_reversal_at = ? WHERE next_reversal_at IS NOT NULL", time.Now().UTC().Add(-time.Second))
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := x.settlements.RetryReversals(); err != nil {
				x.t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestReversalIsRepeatedUntilItIsAccepted(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	before := testutil.Books(t, x.db)
	client := newRefuser(t)
	res := x.confirm("buy", 3, client.url)

	receive(t, client.reversals)
	previous := time.Duration(0)
	for attempt := 1; attempt <= 3; attempt++ {
		s := x.waitReversal(res.ReservationID, "pending", attempt)
		wait := time.Until(*s.NextReversalAt)
		if wait <= previous {
			t.Errorf("wait after attempt %d is %s, want more than %s", attempt, wait, previous)
		}
		previous = wait
		if err := x.settlements.RetryReversals(); err != nil { // too early
			t.Error(err)
		}
		if attempt == 3 {
			client.accept.Store(true)
		}
		x.retry()
		if got := receive(t, client.reversals); *got.ReservationID != res.ReservationID || got.Quantity != 3 {
			t.Errorf("unexpected reversal: %+v", got)
		}
	}
	x.waitReversal(res.ReservationID, "accepted", 4)
	x.retry()
	x.retry()
	x.waitReversal(res.ReservationID, "accepted", 4)
	if n := len(client.reversals); n != 0 {
		t.Errorf("%d messages more than attempts", n)
	}
	x.wantBooks(before) // the attempts never touch our own books
}

func TestReversalIsGivenUpAfterTheLastAttempt(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 1)
	client := newRefuser(t)
	res := x.confirm("buy", 1, client.url)
	receive(t, client.reversals)
	x.waitReversal(res.ReservationID, "pending", 1)
	x.db.Exec("UPDATE protocol_settlements SET reversal_attempts = 19")
	x.retry()
	receive(t, client.reversals)
	x.waitReversal(res.ReservationID, "abandoned", 20)
}

// Over a WebSocket nobody knows whether a message arrived until the client
// answers it.
func TestReversalOverWebSocketNeedsAnAnswer(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 50 * time.Millisecond})
	x.quote("ask", "100", 1)
	stranger, c := x.dial(), x.dial()
	stranger.login(testutil.Bank(t, x.db, "stranger").APIKey)
	c.login(x.bank.APIKey)
	res := x.confirm("buy", 1, "http://unused.invalid")
	x.waitSettlement(res.ReservationID, "stock_delivered")
	time.Sleep(60 * time.Millisecond)
	if err := x.settlements.FailOverdue(); err != nil {
		t.Fatal(err)
	}
	reversal := func() (message protocol.ReceiveStockRequest) {
		t.Helper()
		for message.Type != "reversal" {
			c.event("receive_stock", &message)
		}
		return message
	}
	message := reversal()
	stranger.call("receive_stock", message)
	x.waitReversal(res.ReservationID, "pending", 1)
	x.retry()
	message = reversal()
	x.waitReversal(res.ReservationID, "pending", 2)
	if _, code := c.call("receive_stock", message); code != "" {
		t.Fatal(code)
	}
	x.waitReversal(res.ReservationID, "accepted", 2)
}
