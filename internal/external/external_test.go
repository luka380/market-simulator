package external_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/app"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/simulation"
	"github.com/market-simulator/internal/testutil"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = io.Discard
	log.SetOutput(io.Discard)
	m.Run()
}

const adminKey = "admin"

// simulator is a whole service with its own database and web server.
type simulator struct {
	*app.App
	t       *testing.T
	db      *gorm.DB
	url     string
	listing model.Listing
}

// newSimulator starts a service that lists one stock at 100. The options may be
// changed before it starts.
func newSimulator(t *testing.T, ticker string, change func(*app.Options)) *simulator {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	url := "http://" + srv.Listener.Addr().String()
	db := testutil.NewDB(t)
	options := app.Options{
		Now: time.Now, AdminKey: adminKey, SelfURL: url, RateLimitPerMinute: 1_000_000,
		Callbacks: protocol.NewHTTPClient(true), AllowPrivateSockets: true,
		ReservationTTL: time.Minute, SettlementTimeout: time.Minute, AgentOrderTTL: time.Minute,
	}
	if change != nil {
		change(&options)
	}
	s := &simulator{App: app.New(db, options), t: t, db: db, url: url, listing: testutil.Listing(t, db, ticker, "100")}
	srv.Config.Handler = s.Router
	srv.Start()
	t.Cleanup(srv.Close)
	return s
}

// admin calls the admin API.
func (s *simulator) admin(path, body string) {
	s.t.Helper()
	req, _ := http.NewRequest("POST", s.url+"/api/admin"+path, strings.NewReader(body))
	req.Header.Set("X-Admin-Key", adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		answer, _ := io.ReadAll(resp.Body)
		s.t.Fatalf("%s: %d %s", path, resp.StatusCode, answer)
	}
}

// tradeAt lets the agents of s trade on the exchange of other.
func (s *simulator) tradeAt(other *simulator, webSocket bool) model.Bank {
	s.t.Helper()
	account := testutil.Bank(s.t, other.db, fmt.Sprint("account", time.Now().UnixNano()))
	base := other.url + "/exchanges/1/protocol"
	request := map[string]string{"name": "Other simulator", "base_url": base, "protocol_key": account.APIKey}
	if webSocket {
		request["websocket_url"] = "ws" + strings.TrimPrefix(base, "http") + "/ws"
	}
	body, _ := json.Marshal(request)
	s.admin("/exchanges/add-external", string(body))
	s.admin("/agent-external-trading", `{"buy_enabled":true,"sell_enabled":true}`)
	return account
}

// quote rests an order of a new agent in the book and returns the agent.
func (s *simulator) quote(direction, price string, quantity int64) uint64 {
	s.t.Helper()
	agent := testutil.Agent(s.t, s.db, "100000", s.listing.ID, quantity)
	if err := s.db.Exec("DELETE FROM market_totals").Error; err != nil {
		s.t.Fatal(err)
	}
	s.start()
	p := testutil.Dec(price)
	if _, _, err := s.Engine.SubmitOrder(&model.OrderBookEntry{
		ListingID: s.listing.ID, Direction: direction, OrderType: "limit", Price: &p, Quantity: quantity, RemainingQuantity: quantity,
		AgentID: &agent.ID, Status: "active",
	}); err != nil {
		s.t.Fatal(err)
	}
	return agent.ID
}

func (s *simulator) start() {
	s.t.Helper()
	testutil.StartTotals(s.t, s.db)
}

func (s *simulator) wantConserved() {
	s.t.Helper()
	report, err := service.NewAdminService(s.db, repository.NewSystemSettingRepository(s.db), repository.NewAgentRepository(s.db)).CheckConservation()
	if err != nil || !report.ConservationOK {
		s.t.Errorf("conservation: %+v, %v", report, err)
	}
}

// script is an agent that does what the test wants.
type script []simulation.AgentAction

func (s script) Decide(view simulation.View) []simulation.AgentAction {
	actions := slices.Clone(s)
	for i := range actions {
		actions[i].ListingID = 1 // the only one
	}
	return actions
}

// send lets one agent carry out actions on the external exchange.
func (s *simulator) send(agentID uint64, actions ...simulation.AgentAction) {
	s.t.Helper()
	s.External.Agents["day_trader"] = script(actions)
	if err := s.External.VisitNow([]model.SimAgent{testutil.LoadAgent(s.t, s.db, agentID)}, 1, 1); err != nil {
		s.t.Fatal(err)
	}
}

func market(direction string, quantity int64) simulation.AgentAction {
	return simulation.AgentAction{Direction: direction, OrderType: "market", Quantity: quantity}
}

func limit(direction, price string, quantity int64) simulation.AgentAction {
	return simulation.AgentAction{Direction: direction, OrderType: "limit", Price: testutil.Dec(price), Quantity: quantity}
}

// eventually repeats a check until it holds, because the simulators talk to each
// other in the background. Waiting times of the trades are skipped.
func (s *simulator) eventually(what string, holds func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if holds() {
			return
		}
		s.db.Exec("UPDATE external_trades SET next_try_at = ?", time.Now().UTC().Add(-time.Second))
		if err := s.External.Advance(); err != nil {
			s.t.Fatal(err)
		}
	}
	var trades []model.ExternalTrade
	var orders []model.ExternalOrder
	s.db.Find(&trades)
	s.db.Find(&orders)
	s.t.Fatalf("not in time: %s\ntrades: %+v\norders: %+v", what, trades, orders)
}

// whileRunning waits for something that a running simulation does by itself. Unlike eventually it
// does not push the settlements, which would keep the simulation from its database. How long this
// takes depends on the machine, so the limit is only there to end a simulation that has stopped.
func (s *simulator) whileRunning(what string, holds func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if holds() {
			return
		}
	}
	s.t.Fatalf("not in time: %s", what)
}

func (s *simulator) waitTrades(status string, count int64) {
	s.t.Helper()
	s.eventually(fmt.Sprintf("%d trades %s", count, status), func() bool {
		var n int64
		s.db.Model(&model.ExternalTrade{}).Where("status = ?", status).Count(&n)
		return n == count
	})
}

func (s *simulator) wantAgent(id uint64, cash, locked string, units, lockedUnits int64) {
	s.t.Helper()
	agent := testutil.LoadAgent(s.t, s.db, id)
	testutil.WantDecimal(s.t, "cash", agent.CashBalance, cash)
	testutil.WantDecimal(s.t, "locked cash", agent.LockedCash, locked)
	var h model.ExternalHolding
	s.db.Where("agent_id = ?", id).Limit(1).Find(&h)
	if h.Quantity != units || h.LockedQuantity != lockedUnits {
		s.t.Errorf("agent holds %d units (%d locked), want %d (%d)", h.Quantity, h.LockedQuantity, units, lockedUnits)
	}
}

// both runs a test over REST and over a WebSocket.
func both(t *testing.T, test func(t *testing.T, webSocket bool)) {
	t.Run("REST", func(t *testing.T) { test(t, false) })
	t.Run("WebSocket", func(t *testing.T) { test(t, true) })
}

func TestAgentBuysAndSellsOnAnotherSimulator(t *testing.T) {
	both(t, func(t *testing.T, webSocket bool) {
		a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
		a.tradeAt(b, webSocket)
		seller := b.quote("ask", "101", 10)
		trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
		a.start()

		a.send(trader, market("bid", 4))
		a.waitTrades("settled", 1)
		a.wantAgent(trader, "9596", "0", 4, 0)
		if got := testutil.LoadAgent(t, b.db, seller).CashBalance.String(); got != "100404" {
			t.Errorf("the seller has %s, want 100404", got)
		}
		if connected := b.WebSockets.HasConnections(); connected != webSocket {
			t.Errorf("connected over WebSocket: %v, want %v", connected, webSocket)
		}

		buyer := b.quote("bid", "99", 10)
		a.send(trader, market("ask", 3))
		a.waitTrades("settled", 2)
		a.wantAgent(trader, "9893", "0", 1, 0)
		held := testutil.LoadHolding(t, b.db, buyer, b.listing.ID)
		if held.Quantity != 13 {
			t.Errorf("the buyer has %d units, want 13", held.Quantity)
		}
		a.wantConserved()
		b.wantConserved()
	})
}

func TestOrderWaitsOnAnotherSimulator(t *testing.T) {
	both(t, func(t *testing.T, webSocket bool) {
		a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
		a.tradeAt(b, webSocket)
		trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
		a.start()
		a.send(trader, limit("bid", "95", 10))
		a.wantAgent(trader, "10000", "950", 0, 0)
		b.quote("ask", "95", 3)
		b.quote("ask", "90", 4) // the waiting order sets the price
		a.waitTrades("settled", 2)
		a.wantAgent(trader, "9335", "285", 7, 0)

		// When its time is over, the rest is released.
		a.db.Exec("UPDATE external_orders SET expires_at = ?, next_try_at = ?", time.Now().UTC(), time.Now().UTC())
		closed := func() bool {
			var order model.ExternalOrder
			a.db.Order("id DESC").First(&order)
			return order.Status == model.ExternalOrderClosed
		}
		a.eventually("the order is closed", closed)
		a.wantAgent(trader, "9335", "0", 7, 0)
		var remote model.BankOrder
		b.db.First(&remote)
		if remote.Status != "cancelled" || remote.FilledQuantity != 7 {
			t.Errorf("the order there is %s with %d filled", remote.Status, remote.FilledQuantity)
		}

		a.send(trader, limit("ask", "105", 5))
		a.wantAgent(trader, "9335", "0", 7, 5)
		b.quote("bid", "110", 5)
		a.waitTrades("settled", 3)
		a.eventually("the order is closed", closed) // nothing is left of it
		a.wantAgent(trader, "9860", "0", 2, 0)
		a.wantConserved()
		b.wantConserved()
	})
}

func TestOrderThatMatchesAtOnce(t *testing.T) {
	both(t, func(t *testing.T, webSocket bool) {
		a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
		a.tradeAt(b, webSocket)
		b.quote("ask", "99", 4)
		b.quote("ask", "100", 4)
		trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
		a.start()
		a.send(trader, limit("bid", "100", 8)) // both fills can be faster than the answer
		a.waitTrades("settled", 2)
		a.wantAgent(trader, "9204", "0", 8, 0)
		a.wantConserved()
		b.wantConserved()
	})
}

// The other side of the trade is a bank that never delivers.
func TestTradeThatFailsForOthersCostsNothing(t *testing.T) {
	both(t, func(t *testing.T, webSocket bool) {
		a := newSimulator(t, "AAA", nil)
		b := newSimulator(t, "BBB", func(o *app.Options) { o.SettlementTimeout = 700 * time.Millisecond })
		a.tradeAt(b, webSocket)
		silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		t.Cleanup(silent.Close)
		price := testutil.Dec("100")
		if _, _, err := b.Market.PlaceOrder(testutil.Bank(t, b.db, "silent").ID, service.PlaceOrderRequest{
			ListingID: b.listing.ID, Direction: "sell", OrderType: "limit", Quantity: 5, LimitValue: &price, CallbackURL: silent.URL,
		}); err != nil {
			t.Fatal(err)
		}
		trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
		a.start()
		a.send(trader, market("bid", 5))
		a.eventually("the payment has arrived", func() bool {
			var s model.ProtocolSettlement
			b.db.Where("reservation_id IS NOT NULL").First(&s)
			return s.Status == model.SettlementPaymentReceived
		})
		a.wantAgent(trader, "10000", "500", 0, 0) // not final yet
		time.Sleep(800 * time.Millisecond)
		if err := b.Settlements.FailOverdue(); err != nil {
			t.Fatal(err)
		}
		a.waitTrades("failed", 1)
		a.wantAgent(trader, "10000", "0", 0, 0)
		a.eventually("the reversal is accepted", func() bool {
			var s model.ProtocolSettlement
			b.db.Where("reservation_id IS NOT NULL").First(&s)
			return s.ReversalStatus == "accepted"
		})
		a.wantConserved()
	})
}

func TestUnreachableTraderGetsNothing(t *testing.T) {
	a := newSimulator(t, "AAA", func(o *app.Options) { o.SelfURL = "http://127.0.0.1:1" })
	b := newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	seller := b.quote("ask", "100", 5)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	a.send(trader, market("bid", 5))
	a.waitTrades("failed", 1)
	a.wantAgent(trader, "10000", "0", 0, 0)
	if h := testutil.LoadHolding(t, b.db, seller, b.listing.ID); h.Quantity != 5 {
		t.Errorf("the seller has %d units left, want 5", h.Quantity)
	}
	a.wantConserved()
	b.wantConserved()
}

// forgetful carries out every request but loses the first answer to each kind.
type forgetful struct {
	http.RoundTripper
	mu   sync.Mutex
	lost map[string]bool
}

func (f *forgetful) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := f.RoundTripper.RoundTrip(r)
	kind := r.URL.Path[strings.LastIndex(r.URL.Path, "/"):]
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil && slices.Contains([]string{"/confirm", "/receive-payment", "/receive-stock", "/orders"}, kind) && !f.lost[kind] {
		f.lost[kind] = true
		resp.Body.Close()
		return nil, errors.New("the connection was lost")
	}
	return resp, err
}

func TestLostAnswersDoNotTradeTwice(t *testing.T) {
	transport := &forgetful{RoundTripper: protocol.NewHTTPClient(true).Transport, lost: make(map[string]bool)}
	a := newSimulator(t, "AAA", func(o *app.Options) { o.Callbacks.Transport = transport })
	b := newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	seller := b.quote("ask", "100", 5)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	a.send(trader, market("bid", 5))
	a.waitTrades("settled", 1)
	a.wantAgent(trader, "9500", "0", 5, 0)
	b.quote("bid", "100", 5)
	a.send(trader, market("ask", 5))
	a.waitTrades("settled", 2)
	a.wantAgent(trader, "10000", "0", 0, 0)
	if len(transport.lost) != 3 {
		t.Errorf("answers lost: %v", transport.lost)
	}
	if got := testutil.LoadAgent(t, b.db, seller).CashBalance.String(); got != "100500" {
		t.Errorf("the seller has %s, want 100500", got)
	}
	a.wantConserved()
	b.wantConserved()
}

func TestOrderWithALostAnswerIsFoundAgain(t *testing.T) {
	transport := &forgetful{RoundTripper: protocol.NewHTTPClient(true).Transport, lost: make(map[string]bool)}
	a := newSimulator(t, "AAA", func(o *app.Options) { o.Callbacks.Transport = transport })
	b := newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	a.External.Agents["day_trader"] = script{limit("bid", "95", 10)}
	_ = a.External.VisitNow([]model.SimAgent{testutil.LoadAgent(t, a.db, trader)}, 1, 1)
	if !transport.lost["/orders"] {
		t.Fatal("the answer arrived")
	}
	look := func() {
		t.Helper()
		past := time.Now().UTC().Add(-2 * time.Minute)
		if err := a.db.Exec("UPDATE external_orders SET created_at = ?, next_try_at = ?", past, past).Error; err != nil {
			t.Fatal(err)
		}
		if err := a.External.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	look()
	a.wantAgent(trader, "10000", "950", 0, 0) // still locked for the order
	b.quote("ask", "95", 10)
	a.waitTrades("settled", 1)
	a.wantAgent(trader, "9050", "0", 10, 0)

	// An order that never arrived ends, and its lock with it.
	if err := a.db.Create(&model.ExternalOrder{AgentID: trader, ExchangeID: 1, Token: "unknown", Ticker: "BBB", Direction: "sell",
		Price: testutil.Dec("100"), Quantity: 4, Status: model.ExternalOrderOpen, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	a.db.Exec("UPDATE external_holdings SET locked_quantity = 4")
	look()
	a.wantAgent(trader, "9050", "0", 10, 0)
	a.wantConserved()
	b.wantConserved()
}

func TestAgentsLeaveBadOffers(t *testing.T) {
	a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	trader := testutil.Agent(t, a.db, "300", 0, 0).ID
	a.start()
	b.quote("ask", "106", 5) // the listing says 100
	a.send(trader, market("bid", 1))
	b.quote("ask", "100", 5)
	a.send(trader, market("bid", 4)) // costs more than the agent has
	a.send(trader, limit("bid", "50", 7))
	a.send(trader, market("ask", 1), limit("ask", "50", 1)) // it owns nothing
	a.wantAgent(trader, "300", "0", 0, 0)
	var left int64
	b.db.Model(&model.OrderBookEntry{}).Where("status <> 'active'").Count(&left)
	if left != 0 {
		t.Errorf("%d orders are still reserved", left)
	}
	var known int64
	a.db.Model(&model.ExternalTrade{}).Count(&known)
	if known != 0 {
		t.Errorf("%d trades were begun", known)
	}
}

func TestSwitchesDecideWhatAgentsMayDo(t *testing.T) {
	a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	b.quote("ask", "100", 20)
	b.quote("bid", "99", 20)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	a.send(trader, market("bid", 5))
	a.waitTrades("settled", 1)
	for _, step := range []struct {
		switches string
		settled  int64
	}{
		{`{"buy_enabled":false,"sell_enabled":false}`, 1},
		{`{"buy_enabled":false,"sell_enabled":true}`, 2},
		{`{"buy_enabled":true,"sell_enabled":false}`, 3},
	} {
		a.admin("/agent-external-trading", step.switches)
		a.send(trader, market("bid", 1), market("ask", 1))
		a.waitTrades("settled", step.settled)
	}
	a.db.Exec("UPDATE external_exchanges SET active = false")
	a.send(trader, market("bid", 1))
	a.waitTrades("settled", 3)
	a.wantAgent(trader, "9499", "0", 5, 0)
}

// Anyone can call the callback addresses.
func TestStrangersCannotDeliver(t *testing.T) {
	a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
	a.tradeAt(b, false)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	a.send(trader, limit("bid", "95", 10))
	var order model.ExternalOrder
	a.db.First(&order)
	call := func(token string, stock protocol.ReceiveStockRequest) int {
		body, _ := json.Marshal(stock)
		resp, err := http.Post(a.url+"/protocol/"+token+"/receive-stock", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	stock := func(quantity int64, price, total string) protocol.ReceiveStockRequest {
		number := uint64(77)
		return protocol.ReceiveStockRequest{
			SettlementReference: protocol.SettlementReference{OrderID: order.RemoteID, SettlementID: &number}, Ticker: "BBB",
			Quantity: quantity, Price: testutil.Dec(price), TotalCost: testutil.Dec(total), Type: "delivery",
		}
	}
	for name, test := range map[string]struct {
		token string
		stock protocol.ReceiveStockRequest
		want  int
	}{
		"unknown token": {"guess", stock(1, "95", "95"), http.StatusNotFound},
		"too much":      {order.Token, stock(11, "95", "1045"), http.StatusConflict},
		"too expensive": {order.Token, stock(1, "96", "96"), http.StatusConflict},
		"wrong total":   {order.Token, stock(1, "95", "90"), http.StatusConflict},
	} {
		if got := call(test.token, test.stock); got != test.want {
			t.Errorf("%s: got %d, want %d", name, got, test.want)
		}
	}
	// The first report of a fill can be faster than the number of the order.
	a.db.Exec("UPDATE external_orders SET remote_id = NULL")
	resp, err := http.Post(a.url+"/protocol/"+order.Token+"/webhook/order-fill", "application/json", strings.NewReader(`{"order_id":1}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("report of a fill: %v, %v", resp, err)
	}
	a.db.Exec("UPDATE external_orders SET remote_id = ?", *order.RemoteID)
	reversal := stock(1, "95", "95")
	reversal.Type = "reversal"
	if got := call(order.Token, reversal); got != http.StatusOK {
		t.Errorf("reversal of nothing: got %d, want 200", got)
	}
	a.wantAgent(trader, "10000", "950", 0, 0)
}

func TestServiceStoppedBeforeItConfirmed(t *testing.T) {
	a, b := newSimulator(t, "AAA", nil), newSimulator(t, "BBB", nil)
	account := a.tradeAt(b, false)
	b.quote("ask", "100", 5)
	trader := testutil.Agent(t, a.db, "10000", 0, 0).ID
	a.start()
	res, err := b.Market.Reserve(account.ID, b.listing.ID, "buy", 5)
	if err != nil {
		t.Fatal(err)
	}
	a.db.Exec("UPDATE sim_agents SET locked_cash = 500")
	trade := model.ExternalTrade{
		AgentID: trader, ExchangeID: 1, Token: "secret", ReservationID: &res.ReservationID, Ticker: "BBB", Direction: "buy",
		Quantity: 5, Price: testutil.Dec("100"), TotalCost: testutil.Dec("500"), Status: model.ExternalTradeReserved, NextTryAt: time.Now().UTC(),
	}
	if err := a.db.Create(&trade).Error; err != nil {
		t.Fatal(err)
	}
	a.waitTrades("settled", 1) // after the start, Advance finds it
	a.wantAgent(trader, "9500", "0", 5, 0)
	a.wantConserved()
}

// Two simulators run with their usual agents, who trade on both.
func TestSimulatorsTradeWithEachOther(t *testing.T) {
	sims := [2]*simulator{}
	for i, ticker := range []string{"AAA", "BBB"} {
		s := newSimulator(t, ticker, func(o *app.Options) { o.Seed = int64(i); o.AgentOrderTTL = 2 * time.Second })
		sims[i] = s
		for _, archetype := range []string{"market_maker", "day_trader", "day_trader", "institutional", "trend_follower"} {
			for range 4 {
				agent := testutil.Agent(t, s.db, "1000000", s.listing.ID, 500)
				s.db.Model(&agent).Update("archetype", archetype)
			}
		}
		s.start()
	}
	sims[0].tradeAt(sims[1], true)
	sims[1].tradeAt(sims[0], false)
	ctx, stop := context.WithCancel(context.Background())
	var running sync.WaitGroup
	for _, s := range sims {
		running.Go(func() { s.Simulation(20 * time.Millisecond).Start(ctx) })
	}
	settled := func(s *simulator, direction string) (n int64) {
		s.db.Model(&model.ExternalTrade{}).Where("status = 'settled' AND direction = ?", direction).Count(&n)
		return n
	}
	for _, s := range sims {
		s.whileRunning("purchases and sales", func() bool { return settled(s, "buy") >= 5 && settled(s, "sell") >= 2 })
	}
	stop()
	running.Wait()
	for _, s := range sims {
		s.admin("/agent-external-trading", `{"buy_enabled":false,"sell_enabled":false}`)
	}
	for _, s := range sims {
		s.eventually("nothing is open", func() bool {
			var open int64
			s.db.Model(&model.ExternalOrder{}).Where("status = 'open'").Count(&open)
			if open > 0 {
				s.db.Exec("UPDATE external_orders SET next_try_at = ?, expires_at = ?", time.Now().UTC(), time.Now().UTC().Add(-time.Hour))
				return false
			}
			s.db.Model(&model.ExternalTrade{}).Where("status NOT IN ('settled','failed')").Count(&open)
			return open == 0
		})
		s.wantConserved()
		var locked int64
		s.db.Model(&model.ExternalHolding{}).Where("locked_quantity <> 0 OR quantity < 0").Count(&locked)
		if locked != 0 {
			t.Errorf("%d holdings are still locked or negative", locked)
		}
	}
	for i, s := range sims { // what the agents own there has left the other market
		other := sims[1-i]
		var units, fills int64
		s.db.Model(&model.ExternalHolding{}).Select("COALESCE(SUM(quantity),0)").Scan(&units)
		other.db.Raw(`SELECT COALESCE(SUM(CASE direction WHEN 'buy' THEN quantity ELSE -quantity END),0) FROM protocol_settlements WHERE status = 'settled'`).Scan(&fills)
		if units != fills {
			t.Errorf("agents own %d units there, the exchange sold %d", units, fills)
		}
	}
}
