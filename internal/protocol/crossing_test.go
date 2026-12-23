package protocol_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// agentOrder puts a limit order of an agent into the book.
func (x *exchange) agentOrder(agent uint64, direction, price string, qty int64) {
	x.t.Helper()
	p := testutil.Dec(price)
	if _, _, err := x.engine.SubmitOrder(&model.OrderBookEntry{
		ListingID: x.listing.ID, Direction: direction, OrderType: "limit", Price: &p,
		Quantity: qty, RemainingQuantity: qty, AgentID: &agent, Status: "active",
	}); err != nil {
		x.t.Fatal(err)
	}
}

func TestAgentsDoNotCrossTheirOwnOrders(t *testing.T) {
	x := newExchange(t)
	agent := testutil.Agent(t, x.db, "10000", x.listing.ID, 20)
	x.agentOrder(agent.ID, "ask", "100", 5)
	x.agentOrder(agent.ID, "ask", "103", 6)
	x.agentOrder(agent.ID, "bid", "101", 7)
	if b := x.book(); len(b.Bids) != 1 || len(b.Asks) != 1 || b.Asks[0].TotalQuantity != 6 {
		t.Errorf("unexpected book: %+v", b)
	}
	if h := testutil.LoadHolding(t, x.db, agent.ID, x.listing.ID); h.LockedQuantity != 6 {
		t.Errorf("%d units are locked, want 6", h.LockedQuantity)
	}
	x.agentOrder(agent.ID, "ask", "101", 1)
	if b := x.book(); len(b.Bids) != 0 || len(b.Asks) != 2 {
		t.Errorf("unexpected book: %+v", b)
	}
	testutil.WantDecimal(t, "locked cash", testutil.LoadAgent(t, x.db, agent.ID).LockedCash, "0")
}

// While an order is reserved, others can pass it. When it comes back it has to
// trade with them.
func TestReturningOrdersTradeInsteadOfCrossing(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 5)
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	res, err := client.Reserve("TST", "buy", 3)
	if err != nil {
		t.Fatal(err)
	}
	_, bid := x.place(testutil.Bank(t, x.db, "other").APIKey, `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":4,"limit_value":"101"}`)
	if bid.Status != "active" {
		t.Fatalf("the bid is %s", bid.Status)
	}
	if err := client.Cancel(res.ReservationID); err != nil {
		t.Fatal(err)
	}
	if b := x.book(); len(b.Bids) != 0 || len(b.Asks) != 1 || b.Asks[0].TotalQuantity != 1 {
		t.Errorf("unexpected book: %+v", b)
	}
	var order model.BankOrder
	x.db.First(&order, bid.OrderID)
	if order.Status != "filled" {
		t.Errorf("the bid is %s, want filled", order.Status)
	}
}

func TestReturnedFillTradesInsteadOfCrossing(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 50 * time.Millisecond})
	back := newCounterparty(t, http.StatusOK)
	seller, unreliable := testutil.Bank(t, x.db, "seller").APIKey, testutil.Bank(t, x.db, "unreliable").APIKey
	_, sale := x.place(seller, `{"ticker":"TST","direction":"sell","order_type":"limit","quantity":4,"limit_value":"100"}`)
	x.place(unreliable, fmt.Sprintf(`{"ticker":"TST","direction":"buy","order_type":"market","quantity":4,"callback_url":%q}`, back.URL))
	x.quote("bid", "102", 4) // nothing is for sale at the moment
	time.Sleep(60 * time.Millisecond)
	if err := x.settlements.FailOverdue(); err != nil {
		t.Fatal(err)
	}
	if b := x.book(); len(b.Bids) != 0 || len(b.Asks) != 0 {
		t.Errorf("unexpected book: %+v", b)
	}
	order, err := protocol.NewClient(local, x.url, seller).PollOrder(sale.OrderID)
	if err != nil || order.Status != "filled" || order.TotalFilledCost != "408.00" {
		t.Errorf("the sale: %+v, %v", order, err)
	}
}

func TestAllOrNoneOrdersAreNotShownInTheBook(t *testing.T) {
	x := newExchange(t)
	x.place(x.bank.APIKey, `{"ticker":"TST","direction":"buy","order_type":"limit","quantity":10,"limit_value":"101","all_or_none":true}`)
	x.quote("ask", "100", 4) // too few for the order
	if b := x.book(); len(b.Bids) != 0 || len(b.Asks) != 1 {
		t.Errorf("unexpected book: %+v", b)
	}
}
