package service_test

import (
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

type market struct {
	t       *testing.T
	db      *gorm.DB
	engine  *orderbook.Engine
	svc     *service.MarketService
	listing model.Listing
	bank    model.Bank
}

func newMarket(t *testing.T, ttl time.Duration) *market {
	db := testutil.NewDB(t)
	ob := repository.NewOrderBookRepository(db)
	engine := orderbook.NewEngine(db, ob, repository.NewTradeRepository(db), repository.NewListingRepository(db), repository.NewAgentRepository(db))
	svc := service.NewMarketService(engine, db, repository.NewReservationRepository(db), repository.NewBankOrderRepository(db), ttl)
	return &market{t: t, db: db, engine: engine, svc: svc, listing: testutil.Listing(t, db, "TST", "100"), bank: testutil.Bank(t, db, "main")}
}

// quote rests an agent's limit order and returns its entry ID.
func (m *market) quote(agentID uint64, direction, price string, qty int64) uint64 {
	m.t.Helper()
	p := testutil.Dec(price)
	e, _, err := m.engine.SubmitOrder(&model.OrderBookEntry{
		ListingID: m.listing.ID, Direction: direction, OrderType: "limit", Price: &p,
		Quantity: qty, RemainingQuantity: qty, AgentID: &agentID, Status: "active",
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return e.ID
}

func (m *market) reserve(direction string, qty int64) *service.ReserveResult {
	m.t.Helper()
	res, err := m.svc.Reserve(m.bank.ID, m.listing.ID, direction, qty)
	if err != nil {
		m.t.Fatal(err)
	}
	return res
}

func (m *market) confirm(bankID, reservationID uint64) error {
	_, err := m.svc.Confirm(bankID, reservationID)
	return err
}

func (m *market) wantAgent(id uint64, cash, locked string, qty, lockedQty int64) {
	m.t.Helper()
	a, h := testutil.LoadAgent(m.t, m.db, id), testutil.LoadHolding(m.t, m.db, id, m.listing.ID)
	testutil.WantDecimal(m.t, "cash", a.CashBalance, cash)
	testutil.WantDecimal(m.t, "locked cash", a.LockedCash, locked)
	if h.Quantity != qty || h.LockedQuantity != lockedQty {
		m.t.Errorf("holding = %d (locked %d), want %d (locked %d)", h.Quantity, h.LockedQuantity, qty, lockedQty)
	}
}

func (m *market) wantStatus(reservationID uint64, want string) {
	m.t.Helper()
	res, _, err := m.svc.GetReservation(m.bank.ID, reservationID)
	if err != nil {
		m.t.Fatal(err)
	}
	if res.Status != want {
		m.t.Errorf("reservation = %s, want %s", res.Status, want)
	}
}

func (m *market) tradeCount() (n int64) {
	m.db.Model(&model.Trade{}).Count(&n)
	return n
}

func wantErr(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("err = %v, want one containing %q", err, text)
	}
}

func TestConfirmedBuyPaysTheSellingAgents(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 20).ID
	m.quote(seller, "ask", "101", 10)
	second := m.quote(seller, "ask", "102", 10)

	res := m.reserve("buy", 15)
	testutil.WantDecimal(t, "total price", res.TotalPrice, "1520")
	if res.SecuritiesDelta != "+15" || res.CostDelta != "-1520.00" || res.Ticker != "TST" {
		t.Errorf("unexpected reservation: %+v", res)
	}
	m.wantAgent(seller, "0", "0", 20, 20) // nothing moves before the confirmation

	if err := m.confirm(m.bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.wantStatus(res.ReservationID, "confirmed")
	m.wantAgent(seller, "1520", "0", 5, 5)
	if e := testutil.LoadEntry(t, m.db, second); e.Status != "active" || e.RemainingQuantity != 5 {
		t.Errorf("partly used entry = %s with %d left, want active with 5", e.Status, e.RemainingQuantity)
	}
	var l model.Listing
	m.db.First(&l, m.listing.ID)
	testutil.WantDecimal(t, "listing price", l.Price, "102")
	if l.Volume != 15 {
		t.Errorf("volume = %d, want 15", l.Volume)
	}
}

func TestConfirmedSaleDeliversUnitsToTheBuyingAgent(t *testing.T) {
	m := newMarket(t, time.Minute)
	buyer := testutil.Agent(t, m.db, "1000", m.listing.ID, 0).ID
	m.quote(buyer, "bid", "99", 10)
	res := m.reserve("sell", 10)
	if err := m.confirm(m.bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.wantAgent(buyer, "10", "0", 10, 0)
}

func TestReservationClosesOnlyOnce(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	m.quote(seller, "ask", "100", 10)
	res := m.reserve("buy", 4)

	results := make(chan error, 8)
	for i := range cap(results) {
		go func() {
			if i%2 == 0 {
				results <- m.confirm(m.bank.ID, res.ReservationID)
			} else {
				results <- m.svc.Cancel(m.bank.ID, res.ReservationID)
			}
		}()
	}
	succeeded := 0
	for range cap(results) {
		if <-results == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Errorf("%d of the concurrent calls succeeded, want exactly 1", succeeded)
	}
	if n := m.tradeCount(); n > 1 {
		t.Errorf("%d trades were created for one match", n)
	}
}

func TestReservationHidesLiquidityUntilCancelled(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	m.quote(seller, "ask", "100", 10)
	res := m.reserve("buy", 4)
	_, err := m.svc.Reserve(m.bank.ID, m.listing.ID, "buy", 1)
	wantErr(t, err, "insufficient liquidity")

	other := testutil.Bank(t, m.db, "other")
	wantErr(t, m.svc.Cancel(other.ID, res.ReservationID), "does not belong")
	wantErr(t, m.confirm(other.ID, res.ReservationID), "does not belong")

	if err := m.svc.Cancel(m.bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.reserve("buy", 10)
	m.wantAgent(seller, "0", "0", 10, 10)
	if m.tradeCount() != 0 {
		t.Error("a cancelled reservation must not trade")
	}
}

func TestExpiredReservationIsReleased(t *testing.T) {
	m := newMarket(t, -time.Second) // already expired when created
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	entry := m.quote(seller, "ask", "100", 10)
	res := m.reserve("buy", 10)
	wantErr(t, m.confirm(m.bank.ID, res.ReservationID), "expired")
	if err := m.svc.ExpireReservations(); err != nil {
		t.Fatal(err)
	}
	m.wantStatus(res.ReservationID, "expired")
	if e := testutil.LoadEntry(t, m.db, entry); e.Status != "active" {
		t.Errorf("entry = %s, want active", e.Status)
	}
}

func (m *market) place(bankID uint64, direction, orderType, limit string, qty int64) *service.BankOrderResult {
	m.t.Helper()
	req := service.PlaceOrderRequest{ListingID: m.listing.ID, Direction: direction, OrderType: orderType, Quantity: qty}
	if limit != "" {
		p := testutil.Dec(limit)
		req.LimitValue = &p
	}
	res, err := m.svc.PlaceOrder(bankID, req)
	if err != nil {
		m.t.Fatal(err)
	}
	return res
}

func TestPlaceOrderReportsFillsAndDeltas(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	m.quote(seller, "ask", "100", 4)
	m.quote(seller, "ask", "101", 2)
	got := m.place(m.bank.ID, "buy", "limit", "101", 10)
	if got.Status != "partial" || got.FilledQuantity != 6 || got.RemainingQuantity != 4 || len(got.Fills) != 2 ||
		got.SecuritiesDelta != "+6" || got.CostDelta != "-602.00" {
		t.Errorf("unexpected order: %+v", got)
	}
	m.wantAgent(seller, "602", "0", 4, 0)
}

func TestRestingBankOrderLearnsOfReservationFill(t *testing.T) {
	m := newMarket(t, time.Minute)
	maker := testutil.Bank(t, m.db, "maker")
	ask := m.place(maker.ID, "sell", "limit", "100", 10)
	res := m.reserve("buy", 10)
	wantErr(t, m.svc.CancelOrder(maker.ID, ask.OrderID), "reserved")
	if err := m.confirm(m.bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	got, err := m.svc.GetOrder(maker.ID, ask.OrderID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "filled" || got.FilledQuantity != 10 || got.CostDelta != "+1000.00" {
		t.Errorf("maker's order: status %s, filled %d, cost %s", got.Status, got.FilledQuantity, got.CostDelta)
	}
}

func TestCancelledOrderKeepsItsFillsAndLeavesTheBook(t *testing.T) {
	m := newMarket(t, time.Minute)
	bid := m.place(m.bank.ID, "buy", "limit", "100", 10)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 20).ID
	m.quote(seller, "ask", "100", 4)
	if err := m.svc.CancelOrder(m.bank.ID, bid.OrderID); err != nil {
		t.Fatal(err)
	}
	m.quote(seller, "ask", "100", 6)
	got, _ := m.svc.GetOrder(m.bank.ID, bid.OrderID)
	if got.Status != "cancelled" || got.FilledQuantity != 4 {
		t.Errorf("order = %s with %d filled, want cancelled with 4", got.Status, got.FilledQuantity)
	}
	wantErr(t, m.svc.CancelOrder(m.bank.ID, bid.OrderID), "already cancelled")
}
