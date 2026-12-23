package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

func (m *market) count(table any) (n int64) {
	m.t.Helper()
	if err := m.db.Model(table).Count(&n).Error; err != nil {
		m.t.Fatal(err)
	}
	return n
}

func (m *market) buy(limit string, qty int64) uint64 {
	m.t.Helper()
	price := testutil.Dec(limit)
	order, _, err := m.svc.PlaceOrder(m.bank.ID, service.PlaceOrderRequest{
		ListingID: m.listing.ID, Direction: "buy", OrderType: "limit", Quantity: qty, LimitValue: &price,
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return order.OrderID
}

// age moves everything that has happened so far into the past.
func (m *market) age(by time.Duration) {
	m.t.Helper()
	at := time.Now().UTC().Add(-by)
	for _, change := range []string{
		"UPDATE order_book_entries SET created_at = ?", "UPDATE trades SET executed_at = ?", "UPDATE bank_orders SET updated_at = ?",
		"UPDATE reservations SET created_at = ?", "UPDATE protocol_settlements SET updated_at = ?",
		"UPDATE external_orders SET updated_at = ?", "UPDATE external_trades SET updated_at = ?",
	} {
		if err := m.db.Exec(change, at).Error; err != nil {
			m.t.Fatal(err)
		}
	}
}

func TestRetentionDeletesOnlyWhatEndedLongAgo(t *testing.T) {
	const day = 24 * time.Hour
	m := newMarket(t, time.Minute)
	keeper := service.NewRetentionService(m.db, 30*day)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 100)
	retain := func() {
		t.Helper()
		if _, err := keeper.DeleteBefore(context.Background(), time.Now().Add(-30*day)); err != nil {
			t.Fatal(err)
		}
	}

	// Finished: a filled order, a cancelled one, and one reservation of each end.
	m.quote(seller.ID, "ask", "100", 10)
	m.buy("100", 4)
	if err := m.svc.CancelOrder(m.bank.ID, m.buy("90", 1)); err != nil {
		t.Fatal(err)
	}
	if err := m.confirm(m.bank.ID, m.reserve("buy", 2).ReservationID); err != nil {
		t.Fatal(err)
	}
	if err := m.svc.Cancel(m.bank.ID, m.reserve("buy", 1).ReservationID); err != nil {
		t.Fatal(err)
	}
	m.reserve("buy", 4)
	if _, err := m.svc.Reserve(m.bank.ID, m.listing.ID, "buy", 1); err == nil {
		t.Fatal("the book should be empty now")
	}
	// Still active: that reservation, and a bank order that is partly filled.
	open := m.buy("95", 5)
	m.quote(seller.ID, "ask", "95", 2)

	m.age(29 * day)
	before := testutil.Books(t, m.db)
	retain()
	if after := testutil.Books(t, m.db); after != before {
		t.Errorf("something was deleted too early:\n%s\nbefore:\n%s", after, before)
	}

	m.age(31 * day)
	agent := testutil.LoadAgent(t, m.db, seller.ID)
	retain()
	m.wantAgent(seller.ID, agent.CashBalance.String(), agent.LockedCash.String(), 92, 4)
	if n := m.count(&model.Reservation{}); n != 1 {
		t.Errorf("%d reservations left, want the pending one", n)
	}
	if n := m.count(&model.ReservationMatch{}); n != 1 {
		t.Errorf("%d reservation matches left, want 1", n)
	}
	if n := m.count(&model.Trade{}); n != 1 {
		t.Errorf("%d trades left, want the one of the open order", n)
	}
	order, err := m.svc.GetOrder(m.bank.ID, open)
	if err != nil || order.FilledQuantity != 2 || len(order.Fills) != 1 {
		t.Errorf("open order = %+v, %v", order, err)
	}
	if n := m.count(&model.BankOrder{}); n != 1 {
		t.Errorf("%d bank orders left, want the open one", n)
	}

	// Once these end as well, nothing remains.
	if err := m.svc.CancelOrder(m.bank.ID, open); err != nil {
		t.Fatal(err)
	}
	var pending model.Reservation
	m.db.First(&pending)
	if err := m.svc.Cancel(m.bank.ID, pending.ID); err != nil {
		t.Fatal(err)
	}
	m.db.Exec("UPDATE order_book_entries SET status = 'cancelled'")
	m.age(31 * day)
	retain()
	for _, table := range []any{&model.OrderBookEntry{}, &model.Trade{}, &model.BankOrder{}, &model.BankOrderFill{}, &model.Reservation{}, &model.ReservationMatch{}} {
		if n := m.count(table); n != 0 {
			t.Errorf("%d rows of %T left", n, table)
		}
	}
}

// Agents renew their quotes all the time. Orders that never traded go after an
// hour; what traded, was reserved, is waiting or belongs to a bank stays.
func TestUnfilledOrdersOfAgentsAreDeletedSoon(t *testing.T) {
	m := newMarket(t, time.Minute)
	agent := testutil.Agent(t, m.db, "10000", m.listing.ID, 100)
	cancel := func(id uint64) uint64 {
		t.Helper()
		if done, err := m.engine.CancelStaleAgentOrder(m.listing.ID, id); err != nil || !done {
			t.Fatalf("cancel: %v, %v", done, err)
		}
		return id
	}
	unfilled := cancel(m.quote(agent.ID, "ask", "120", 1))
	kept := []uint64{m.quote(agent.ID, "ask", "110", 1)}
	reserved := m.quote(agent.ID, "ask", "101", 1)
	if err := m.svc.Cancel(m.bank.ID, m.reserve("buy", 1).ReservationID); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, cancel(reserved))
	partly := m.quote(agent.ID, "ask", "100", 5)
	m.buy("100", 2)
	kept = append(kept, cancel(partly))
	if err := m.svc.CancelOrder(m.bank.ID, m.buy("90", 1)); err != nil {
		t.Fatal(err)
	}
	keeper := service.NewRetentionService(m.db, 0)
	remove := func(age time.Duration, want int64) {
		t.Helper()
		if n, err := keeper.DeleteUnfilled(context.Background(), time.Now().Add(-age)); err != nil || n != want {
			t.Errorf("deleted %d, %v; want %d", n, err, want)
		}
	}
	remove(time.Hour, 0)
	m.age(2 * time.Hour)
	remove(time.Hour, 1)
	for _, id := range kept {
		testutil.LoadEntry(t, m.db, id)
	}
	if n := m.count(&model.OrderBookEntry{}); n != int64(len(kept))+2 {
		t.Errorf("%d entries left, and order %d should be gone", n, unfilled)
	}
}

// What agents did among themselves goes after a day, what a bank took part in stays
// for the whole retention time.
func TestTradesBetweenAgentsAreDeletedAfterADay(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller, buyer := testutil.Agent(t, m.db, "0", m.listing.ID, 100), testutil.Agent(t, m.db, "10000", m.listing.ID, 0)
	m.quote(seller.ID, "ask", "100", 3)
	m.quote(buyer.ID, "bid", "100", 3) // both are filled
	open := m.quote(seller.ID, "ask", "101", 9)
	m.quote(buyer.ID, "bid", "101", 1) // filled by one that still waits
	order := m.buy("101", 2)
	if err := m.confirm(m.bank.ID, m.reserve("buy", 4).ReservationID); err != nil {
		t.Fatal(err)
	}
	if n := m.count(&model.Trade{}); n != 4 {
		t.Fatalf("%d trades, want 4", n)
	}
	keeper := service.NewRetentionService(m.db, 30*24*time.Hour)
	clean := func(want int64) {
		t.Helper()
		if n, err := keeper.DeleteAgentTrades(context.Background(), time.Now().Add(-24*time.Hour)); err != nil || n != want {
			t.Errorf("deleted %d, %v; want %d", n, err, want)
		}
	}
	clean(0)
	m.age(25 * time.Hour)
	seen := testutil.LoadAgent(t, m.db, buyer.ID)
	clean(5) // two trades, and the three orders that they filled
	testutil.LoadEntry(t, m.db, open)
	if n := m.count(&model.Trade{}); n != 2 {
		t.Errorf("%d trades left, want the two of the bank", n)
	}
	if got, err := m.svc.GetOrder(m.bank.ID, order); err != nil || len(got.Fills) != 1 {
		t.Errorf("the order of the bank: %+v, %v", got, err)
	}
	m.wantAgent(buyer.ID, seen.CashBalance.String(), "0", 4, 0)
	clean(0)
}

func TestRetentionWaitsForAReversal(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 5)
	m.quote(seller.ID, "ask", "100", 5)
	id := m.reserve("buy", 5).ReservationID
	if _, err := m.svc.FailSettlement(m.startSettlement(id)); err != nil {
		t.Fatal(err)
	}
	keeper := service.NewRetentionService(m.db, time.Hour)
	m.age(2 * time.Hour)
	for _, step := range []struct {
		status string
		left   int64
	}{{"pending", 1}, {"accepted", 0}} {
		m.db.Exec("UPDATE protocol_settlements SET reversal_status = ?", step.status)
		if _, err := keeper.DeleteBefore(context.Background(), time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if n := m.count(&model.ProtocolSettlement{}) + m.count(&model.Reservation{}); n != 2*step.left {
			t.Errorf("reversal %s: %d rows left, want %d", step.status, n, 2*step.left)
		}
	}
}
