package protocol_test

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// confirm reserves and confirms, and returns the reservation.
func (x *exchange) confirm(direction string, qty int64, callbackURL string) *protocol.ReserveResponse {
	x.t.Helper()
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	res, err := client.Reserve("TST", direction, qty)
	if err != nil {
		x.t.Fatal(err)
	}
	if err := client.Confirm(res.ReservationID, callbackURL); err != nil {
		x.t.Fatal(err)
	}
	return res
}

func (x *exchange) pay(res *protocol.ReserveResponse) error {
	return protocol.NewClient(local, x.url, x.bank.APIKey).SendPayment(protocol.ReceivePaymentRequest{
		SettlementReference: forReservation(res.ReservationID), Amount: res.TotalCost, Currency: "USD", Type: "payment",
	})
}

func (x *exchange) deliver(res *protocol.ReserveResponse) error {
	return protocol.NewClient(local, x.url, x.bank.APIKey).DeliverStock(protocol.ReceiveStockRequest{
		SettlementReference: forReservation(res.ReservationID), Ticker: "TST", Quantity: res.Quantity,
		Price: res.Price, TotalCost: res.TotalCost, Type: "delivery",
	})
}

func (x *exchange) wantBooks(want string) {
	x.t.Helper()
	if got := testutil.Books(x.t, x.db); got != want {
		x.t.Errorf("books are\n%swant\n%s", got, want)
	}
}

func TestRefusedSettlementIsReversed(t *testing.T) {
	for direction, path := range map[string]string{"buy": "/receive-stock", "sell": "/receive-payment"} {
		t.Run(direction, func(t *testing.T) {
			x := newExchange(t)
			x.quote("ask", "101", 5)
			x.quote("bid", "99", 5)
			before := testutil.Books(t, x.db)
			back := newCounterparty(t, http.StatusInternalServerError)
			res := x.confirm(direction, 3, back.URL)
			finish := x.pay
			if direction == "sell" {
				finish = x.deliver
				if err := finish(res); err != nil {
					t.Fatal(err)
				}
			}
			x.waitSettlement(res.ReservationID, "settlement_failed")
			x.wantBooks(before)
			back.waitMessage(t, path, "reversal")
			if err := finish(res); err == nil || !strings.Contains(err.Error(), "settlement_failed") {
				t.Errorf("answer after the settlement failed: %v", err)
			}
			x.wantBooks(before)
		})
	}
}

func TestUnpaidPurchaseIsReversedAtTheDeadline(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 500 * time.Millisecond})
	x.quote("ask", "100", 5)
	before := testutil.Books(t, x.db)
	back := newCounterparty(t, http.StatusOK)
	res := x.confirm("buy", 3, back.URL)
	x.waitSettlement(res.ReservationID, "stock_delivered")
	back.waitMessage(t, "/receive-stock", "delivery")

	time.Sleep(600 * time.Millisecond)
	if err := x.pay(res); err == nil {
		t.Error("a late payment was accepted")
	}
	var wg sync.WaitGroup
	for range 4 { // must not reverse more than once
		wg.Go(func() {
			if err := x.settlements.FailOverdue(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	x.waitSettlement(res.ReservationID, "settlement_failed")
	back.waitMessage(t, "/receive-stock", "reversal")
	x.wantBooks(before)
}

// A payment and the deadline may meet. The client must have either the stock
// or its money, never both or neither.
func TestPaymentAndDeadlineCannotBothWin(t *testing.T) {
	for i := range 5 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 100 * time.Millisecond})
			x.quote("ask", "100", 5)
			before := testutil.Books(t, x.db)
			back := newCounterparty(t, http.StatusOK)
			res := x.confirm("buy", 3, back.URL)
			x.waitSettlement(res.ReservationID, "stock_delivered")

			stop := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						_ = x.settlements.FailOverdue()
					}
				}
			})
			time.Sleep(time.Until(res.ExpiresAt.Add(-time.Minute + 95*time.Millisecond)))
			paid := x.pay(res) == nil
			want := "settlement_failed"
			if paid {
				want = "settled"
			}
			x.waitSettlement(res.ReservationID, want)
			close(stop)
			wg.Wait()
			if !paid {
				x.wantBooks(before)
				back.waitMessage(t, "/receive-stock", "reversal")
			} else if testutil.LoadAgent(t, x.db, 1).CashBalance.String() != "1000300" {
				t.Error("the seller did not get the payment that was accepted")
			}
		})
	}
}

// If the service stops during a settlement, nobody is left to finish it. The
// next start has to clean up.
func TestInterruptedSettlementIsReversedAfterARestart(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 200 * time.Millisecond})
	x.quote("ask", "100", 5)
	before := testutil.Books(t, x.db)
	silent := make(chan struct{})
	back := newCounterparty(t, http.StatusOK)
	back.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-silent })
	defer close(silent)
	res := x.confirm("buy", 3, back.URL)
	time.Sleep(250 * time.Millisecond)
	x.waitSettlement(res.ReservationID, "confirming")
	if err := x.settlements.FailOverdue(); err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(res.ReservationID, "settlement_failed")
	x.wantBooks(before)
}

func TestReversalOverWebSocket(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 50 * time.Millisecond})
	x.quote("ask", "100", 5)
	c := x.dial()
	c.login(x.bank.APIKey)
	res := x.confirm("buy", 3, "http://unused.invalid")
	var message protocol.ReceiveStockRequest
	c.event("receive_stock", &message)
	if message.Type != "delivery" {
		t.Fatalf("first message has type %q, want delivery", message.Type)
	}
	time.Sleep(60 * time.Millisecond)
	if err := x.settlements.FailOverdue(); err != nil {
		t.Fatal(err)
	}
	c.event("receive_stock", &message)
	if message.Type != "reversal" || *message.ReservationID != res.ReservationID || message.Quantity != 3 {
		t.Errorf("unexpected reversal: %+v", message)
	}
}

// Accepting it would let the client believe that it has paid, until the
// deadline takes the stock away again.
func TestPaymentMustNameTheReservation(t *testing.T) {
	x := newExchange(t)
	err := protocol.NewClient(local, x.url, x.bank.APIKey).SendPayment(protocol.ReceivePaymentRequest{
		Amount: testutil.Dec("100"), Currency: "USD", Type: "payment",
	})
	if err == nil {
		t.Error("a payment for nothing was accepted")
	}
}

func TestConfirmingAnExpiredReservationIsGone(t *testing.T) {
	for _, noticed := range []bool{false, true} { // by the job that releases it
		x := newExchangeWith(t, settings{callbacks: local, limit: 1000, ttl: time.Millisecond})
		x.quote("ask", "100", 1)
		x.send("POST", "/exchanges/1/protocol/reserve", "X-API-Key", x.bank.APIKey, `{"ticker":"TST","direction":"buy","quantity":1}`)
		time.Sleep(5 * time.Millisecond)
		if noticed {
			if err := x.market.ExpireReservations(); err != nil {
				t.Fatal(err)
			}
		}
		code, body := x.send("POST", "/exchanges/1/protocol/reserve/1/confirm", "X-API-Key", x.bank.APIKey, `{"callback_url":"http://client.example"}`)
		if code != http.StatusGone || !strings.Contains(body, "reservation_expired") {
			t.Errorf("released: %v: %d %s, want 410", noticed, code, body)
		}
	}
}
