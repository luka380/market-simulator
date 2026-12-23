package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

// opened collects the settlements that the engine starts.
type opened []model.ProtocolSettlement

func newSettlingMarket(t *testing.T) (*market, *opened) {
	m := newMarket(t, time.Minute)
	list := &opened{}
	m.engine.OnSettlement(time.Minute, func(s []model.ProtocolSettlement) { *list = append(*list, s...) })
	return m, list
}

// placeSettled places a limit order whose fills have to be settled.
func (m *market) placeSettled(bankID uint64, direction, limit string, qty int64, allOrNone bool) uint64 {
	m.t.Helper()
	price := testutil.Dec(limit)
	order, _, err := m.svc.PlaceOrder(bankID, service.PlaceOrderRequest{
		ListingID: m.listing.ID, Direction: direction, OrderType: "limit", Quantity: qty, LimitValue: &price,
		AllOrNone: allOrNone, CallbackURL: "http://client",
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return order.OrderID
}

func (m *market) wantOrder(bankID, orderID uint64, status string, filled int64) {
	m.t.Helper()
	order, err := m.svc.GetOrder(bankID, orderID)
	if err != nil {
		m.t.Fatal(err)
	}
	if order.Status != status || order.FilledQuantity != filled {
		m.t.Errorf("order %d is %s with %d filled, want %s with %d", orderID, order.Status, order.FilledQuantity, status, filled)
	}
}

func (m *market) complete(s model.ProtocolSettlement) []model.ProtocolSettlement {
	m.t.Helper()
	ended, err := m.svc.CompleteOrderSettlement(&s)
	if err != nil {
		m.t.Fatal(err)
	}
	return ended
}

func (m *market) wantConserved() {
	m.t.Helper()
	report, err := adminService(m.db).CheckConservation()
	if err != nil || !report.ConservationOK {
		m.t.Errorf("conservation: %+v, %v", report, err)
	}
}

func TestAgentsCannotUseWhatIsNotSettled(t *testing.T) {
	m, list := newSettlingMarket(t)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	buyer := testutil.Agent(t, m.db, "1000", m.listing.ID, 0).ID
	startTotals(t, m.db)
	m.quote(seller, "ask", "100", 10)
	buy := m.placeSettled(m.bank.ID, "buy", "100", 10, false)
	m.wantAgent(seller, "1000", "1000", 0, 0)
	m.quote(buyer, "bid", "90", 5)
	sell := m.placeSettled(m.bank.ID, "sell", "90", 5, false)
	m.wantAgent(buyer, "550", "0", 5, 5)
	m.wantConserved()

	if len(*list) != 2 || *(*list)[0].OrderID != buy || *(*list)[1].OrderID != sell {
		t.Fatalf("settlements: %+v", *list)
	}
	for _, s := range *list {
		if ended := m.complete(s); len(ended) != 1 || ended[0].ID != s.ID {
			t.Errorf("ended: %+v", ended)
		}
		m.wantSettlement(s.ID, "settled")
		_, err := m.svc.CompleteOrderSettlement(&s)
		wantErr(t, err, "ended")
		wantErr(t, m.fail(&s), "ended")
	}
	m.wantAgent(seller, "1000", "0", 0, 0)
	m.wantAgent(buyer, "550", "0", 5, 0)
	m.wantConserved()
}

func TestFailedFillIsUndone(t *testing.T) {
	m, list := newSettlingMarket(t)
	seller := testutil.Agent(t, m.db, "7", m.listing.ID, 10).ID
	buyer := testutil.Agent(t, m.db, "1000", m.listing.ID, 3).ID
	startTotals(t, m.db)
	m.quote(seller, "ask", "100", 4)
	m.quote(buyer, "bid", "90", 5)
	sell := m.placeSettled(m.bank.ID, "sell", "90", 5, false)
	buy := m.placeSettled(m.bank.ID, "buy", "100", 6, false) // 2 units keep waiting
	volume := func() int64 {
		var l model.Listing
		m.db.First(&l, m.listing.ID)
		return l.Volume
	}
	traded := volume()
	for _, s := range *list {
		if err := m.fail(&s); err != nil {
			t.Fatal(err)
		}
		m.wantSettlement(s.ID, "settlement_failed")
	}
	m.wantAgent(seller, "7", "0", 10, 0)
	m.wantAgent(buyer, "1000", "0", 3, 0)
	m.wantOrder(m.bank.ID, buy, "cancelled", 0)
	m.wantOrder(m.bank.ID, sell, "cancelled", 0)
	m.wantConserved()
	order, _ := m.svc.GetOrder(m.bank.ID, buy)
	if len(order.Fills) != 2 || order.Fills[1].Quantity != -4 || order.TotalFilledCost != "0.00" {
		t.Errorf("fills: %+v, cost %s", order.Fills, order.TotalFilledCost)
	}
	var reversals int64
	m.db.Model(&model.Trade{}).Where("reversal_of IS NOT NULL").Count(&reversals)
	if reversals != 2 || volume() != traded {
		t.Errorf("%d compensating trades, want 2; volume %d, want %d", reversals, volume(), traded)
	}
	var waiting int64
	m.db.Model(&model.OrderBookEntry{}).Where("status = 'active'").Count(&waiting)
	if waiting != 0 {
		t.Errorf("%d orders still wait in the book", waiting)
	}
}

func TestBothBanksOfATradeHaveToSettle(t *testing.T) {
	for _, failing := range []int{-1, 0, 1} {
		m, list := newSettlingMarket(t)
		other := testutil.Bank(t, m.db, "other")
		sell := m.placeSettled(other.ID, "sell", "100", 10, false)
		buy := m.placeSettled(m.bank.ID, "buy", "100", 10, false)
		if len(*list) != 2 || (*list)[0].GroupID != (*list)[1].GroupID {
			t.Fatalf("settlements: %+v", *list)
		}
		buying, selling := (*list)[0], (*list)[1]
		if failing < 0 {
			if ended := m.complete(buying); len(ended) != 0 {
				t.Errorf("ended before the seller delivered: %+v", ended)
			}
			if ended := m.complete(selling); len(ended) != 2 {
				t.Errorf("ended: %+v", ended)
			}
			m.wantOrder(m.bank.ID, buy, "filled", 10)
			m.wantOrder(other.ID, sell, "filled", 10)
			continue
		}
		done, bad := (*list)[1-failing], (*list)[failing]
		m.complete(done)
		if err := m.fail(&bad); err != nil {
			t.Fatal(err)
		}
		m.wantSettlement(done.ID, "settlement_failed")
		m.wantSettlement(bad.ID, "settlement_failed")
		// The bank that did its part keeps its order.
		m.wantOrder(done.BankID, *done.OrderID, "active", 0)
		m.wantOrder(bad.BankID, *bad.OrderID, "cancelled", 0)
		var entry model.OrderBookEntry
		m.db.Where("bank_order_id = ?", *done.OrderID).First(&entry)
		if entry.Status != "active" || entry.RemainingQuantity != 10 {
			t.Errorf("entry is %s with %d left, want active with 10", entry.Status, entry.RemainingQuantity)
		}
	}
}

func TestReservationWaitsForTheOtherBank(t *testing.T) {
	for _, succeeds := range []bool{true, false} {
		m, list := newSettlingMarket(t)
		seller := testutil.Agent(t, m.db, "0", m.listing.ID, 5).ID
		startTotals(t, m.db)
		other := testutil.Bank(t, m.db, "other")
		m.quote(seller, "ask", "99", 5)
		sell := m.placeSettled(other.ID, "sell", "100", 10, false)
		res := m.reserve("buy", 12)
		own := m.startSettlement(res.ReservationID)
		if ended, err := m.svc.Confirm(m.bank.ID, res.ReservationID); err != nil || len(ended) != 0 {
			t.Fatalf("ended %+v, %v", ended, err)
		}
		m.wantStatus(res.ReservationID, "settling")
		m.wantAgent(seller, "495", "495", 0, 0)
		wantErr(t, m.confirm(m.bank.ID, res.ReservationID), "ended")
		wantErr(t, m.fail(own), "ended") // the client did its part
		if len(*list) != 1 || (*list)[0].GroupID != own.ID {
			t.Fatalf("settlements: %+v", *list)
		}
		if succeeds {
			if ended := m.complete((*list)[0]); len(ended) != 2 {
				t.Errorf("ended: %+v", ended)
			}
			m.wantStatus(res.ReservationID, "confirmed")
			m.wantAgent(seller, "495", "0", 0, 0)
			m.wantOrder(other.ID, sell, "partial", 7)
		} else {
			if err := m.fail(&(*list)[0]); err != nil {
				t.Fatal(err)
			}
			m.wantStatus(res.ReservationID, "cancelled")
			m.wantSettlement(own.ID, "settlement_failed")
			m.wantAgent(seller, "0", "0", 5, 0)
			m.wantOrder(other.ID, sell, "cancelled", 0)
		}
		m.wantConserved()
	}
}

func TestAllOrNoneIsSettledAsAWhole(t *testing.T) {
	m, list := newSettlingMarket(t)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 5).ID
	startTotals(t, m.db)
	other := testutil.Bank(t, m.db, "other")
	m.quote(seller, "ask", "99", 5)
	m.placeSettled(other.ID, "sell", "100", 5, false)
	price := testutil.Dec("100")
	order, _, err := m.svc.PlaceOrder(m.bank.ID, service.PlaceOrderRequest{
		ListingID: m.listing.ID, Direction: "buy", OrderType: "limit", Quantity: 10, LimitValue: &price, AllOrNone: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.wantAgent(seller, "495", "495", 0, 0)
	if err := m.fail(&(*list)[0]); err != nil {
		t.Fatal(err)
	}
	m.wantAgent(seller, "0", "0", 5, 0)
	m.wantOrder(m.bank.ID, order.OrderID, "active", 0) // not half of it
	m.wantConserved()
}

// Someone may have reserved what is left of an order when its bank fails.
func TestFailureLeavesReservedPartAlone(t *testing.T) {
	for _, bought := range []bool{false, true} {
		m, list := newSettlingMarket(t)
		other := testutil.Bank(t, m.db, "other")
		m.quote(testutil.Agent(t, m.db, "1000", m.listing.ID, 0).ID, "bid", "100", 4)
		sell := m.placeSettled(other.ID, "sell", "100", 10, false)
		res := m.reserve("buy", 5)
		if err := m.fail(&(*list)[0]); err != nil {
			t.Fatal(err)
		}
		m.wantOrder(other.ID, sell, "cancelled", 0)
		filled := int64(0)
		if bought {
			filled = 5
			m.startSettlement(res.ReservationID)
			if err := m.confirm(m.bank.ID, res.ReservationID); err != nil {
				t.Fatal(err)
			}
		} else if err := m.svc.Cancel(m.bank.ID, res.ReservationID); err != nil {
			t.Fatal(err)
		}
		m.wantOrder(other.ID, sell, "cancelled", filled)
		var left int64
		m.db.Model(&model.OrderBookEntry{}).Where("bank_order_id = ? AND status IN ('active','reserved')", sell).Count(&left)
		if left != 0 {
			t.Error("the rest of the cancelled order is offered again")
		}
	}
}

func TestReturnedFillDoesNotGrowAReservedPart(t *testing.T) {
	m, list := newSettlingMarket(t)
	bad := testutil.Bank(t, m.db, "bad")
	keeper := m.place(m.bank.ID, "sell", "limit", "100", 10).OrderID
	m.placeSettled(bad.ID, "buy", "100", 4, false)
	client := testutil.Bank(t, m.db, "third")
	res, err := m.svc.Reserve(client.ID, m.listing.ID, "buy", 6)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.fail(&(*list)[0]); err != nil {
		t.Fatal(err)
	}
	m.wantOrder(m.bank.ID, keeper, "active", 0)
	if err := m.confirm(client.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.wantOrder(m.bank.ID, keeper, "partial", 6)
	if _, err := m.svc.Reserve(client.ID, m.listing.ID, "buy", 5); err == nil {
		t.Error("more is offered than the order has left")
	}
	if _, err := m.svc.Reserve(client.ID, m.listing.ID, "buy", 4); err != nil {
		t.Errorf("the returned units are not offered: %v", err)
	}
}

func TestRetentionKeepsUnsettledOrders(t *testing.T) {
	m, list := newSettlingMarket(t)
	m.quote(testutil.Agent(t, m.db, "0", m.listing.ID, 5).ID, "ask", "100", 5)
	m.placeSettled(m.bank.ID, "buy", "100", 5, false)
	keeper := service.NewRetentionService(m.db, time.Hour)
	retain := func() int64 {
		t.Helper()
		m.age(2 * time.Hour)
		if _, err := keeper.DeleteBefore(context.Background(), time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		return m.count(&model.Trade{}) + m.count(&model.BankOrder{}) + m.count(&model.ProtocolSettlement{})
	}
	if n := retain(); n != 3 {
		t.Errorf("%d rows left of an open settlement, want 3", n)
	}
	m.complete((*list)[0])
	if n := retain(); n != 0 {
		t.Errorf("%d rows left after the settlement, want none", n)
	}
}

func TestOpenInterestFollowsTrades(t *testing.T) {
	m, list := newSettlingMarket(t)
	option := model.Option{Ticker: "TSTC", StockID: 1, OptionType: "call", OpenInterest: 100, SettlementDate: time.Now().AddDate(0, 1, 0)}
	if err := m.db.Create(&option).Error; err != nil {
		t.Fatal(err)
	}
	m.db.Model(&m.listing).UpdateColumns(map[string]any{"security_type": "option", "security_id": option.ID})
	m.quote(testutil.Agent(t, m.db, "0", m.listing.ID, 7).ID, "ask", "100", 7)
	m.placeSettled(m.bank.ID, "buy", "100", 7, false)
	want := func(contracts int64) {
		t.Helper()
		var stored model.Option
		m.db.First(&stored, option.ID)
		if stored.OpenInterest != contracts {
			t.Errorf("open interest = %d, want %d", stored.OpenInterest, contracts)
		}
	}
	want(107)
	if err := m.fail(&(*list)[0]); err != nil {
		t.Fatal(err)
	}
	want(100)
}

func TestRetentionDeletesEndedExternalTrades(t *testing.T) {
	m := newMarket(t, time.Minute)
	number, now := uint64(1), time.Now().UTC()
	add := func(orderStatus, fillStatus, tradeStatus string) {
		t.Helper()
		order := model.ExternalOrder{Token: orderStatus + fillStatus, Status: orderStatus, ExpiresAt: now, NextTryAt: now}
		if err := m.db.Create(&order).Error; err != nil {
			t.Fatal(err)
		}
		for _, trade := range []model.ExternalTrade{{OrderID: &order.ID, Status: fillStatus}, {ReservationID: &number, Status: tradeStatus}} {
			trade.NextTryAt = now
			if err := m.db.Create(&trade).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	add(model.ExternalOrderClosed, model.ExternalTradeSettled, model.ExternalTradeFailed)
	add(model.ExternalOrderOpen, model.ExternalTradeSettled, model.ExternalTradeDone)
	retain := func(age time.Duration) (orders, trades int64) {
		t.Helper()
		m.age(age)
		if _, err := service.NewRetentionService(m.db, time.Hour).DeleteBefore(context.Background(), now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		return m.count(&model.ExternalOrder{}), m.count(&model.ExternalTrade{})
	}
	if orders, trades := retain(time.Minute); orders != 2 || trades != 4 {
		t.Errorf("too early: %d orders and %d trades left", orders, trades)
	}
	if orders, trades := retain(2 * time.Hour); orders != 1 || trades != 2 {
		t.Errorf("%d orders and %d trades left, want the open order with its fill and one open trade", orders, trades)
	}
}
