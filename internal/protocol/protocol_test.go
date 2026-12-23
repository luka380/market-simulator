package protocol_test

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/handler"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = io.Discard
	log.SetOutput(io.Discard)
	m.Run()
}

const adminKey = "test-admin-key"

// local may call the servers that the tests start on this machine.
var local = protocol.NewHTTPClient(true)

// exchange is a running simulator with one listed stock, TST, and one bank.
type exchange struct {
	t           *testing.T
	db          *gorm.DB
	engine      *orderbook.Engine
	market      *service.MarketService
	manager     *protocol.WSManager
	settlements *protocol.SettlementExecutor
	url         string // base URL of the protocol API of the listing's exchange
	root        string
	listing     model.Listing
	bank        model.Bank
}

// settings are the parts of the configuration that tests change.
type settings struct {
	callbacks *http.Client
	limit     int
	timeout   time.Duration // for settlements, a minute if zero
	cache     *cache.Cache
}

func newExchange(t *testing.T) *exchange {
	t.Helper()
	return newExchangeWith(t, settings{callbacks: local, limit: 100_000})
}

func newExchangeWith(t *testing.T, s settings) *exchange {
	t.Helper()
	if s.timeout == 0 {
		s.timeout = time.Minute
	}
	db := testutil.NewDB(t)
	limiter := middleware.NewRateLimiter(s.limit)
	listingRepo, stockRepo := repository.NewListingRepository(db), repository.NewStockRepository(db)
	futuresRepo, forexRepo := repository.NewFuturesRepository(db), repository.NewForexRepository(db)
	optionRepo, exchangeRepo := repository.NewOptionRepository(db), repository.NewExchangeRepository(db)
	ob, agentRepo, bankRepo := repository.NewOrderBookRepository(db), repository.NewAgentRepository(db), repository.NewBankRepository(db)
	extRepo := repository.NewExternalExchangeRepository(db)

	engine := orderbook.NewEngine(db, ob, repository.NewTradeRepository(db), listingRepo, agentRepo)
	s.cache.Listen(engine)
	marketSvc := service.NewMarketService(engine, db, repository.NewReservationRepository(db), repository.NewBankOrderRepository(db), time.Minute)
	historySvc := service.NewHistoryService(nil, time.Now)
	listingSvc := service.NewListingService(listingRepo, exchangeRepo, s.cache)
	manager := protocol.NewWSManager()
	feed := protocol.NewFeed(db, manager, protocol.NewWebhooks(s.callbacks, extRepo))
	feed.Listen(engine)
	marketSvc.OnReservationExpired(feed.ReservationExpired)
	settlements := protocol.NewSettlementExecutor(marketSvc, repository.NewProtocolSettlementRepository(db), extRepo, manager, s.callbacks, s.timeout)
	settlements.Listen(engine)
	provider := protocol.NewProviderHandler(listingRepo, stockRepo, exchangeRepo, ob, historySvc, marketSvc, settlements, s.cache)

	router := handler.SetupRouter(handler.NewBankHandler(bankRepo),
		handler.NewExchangeHandler(service.NewExchangeService(exchangeRepo), listingSvc),
		handler.NewSecurityHandler(service.NewSecurityService(stockRepo, futuresRepo, forexRepo, optionRepo, listingRepo)),
		handler.NewListingHandler(listingSvc), handler.NewHistoryHandler(historySvc),
		handler.NewAdminHandler(service.NewAdminService(db, repository.NewSystemSettingRepository(db), agentRepo)),
		handler.NewExchangeRegistryHandler(extRepo, exchangeRepo, "http://self"),
		provider, protocol.NewCallbackHandler(), protocol.NewWSHandler(manager, bankRepo, provider), middleware.APIKeyAuth(cache.Banks{Repo: bankRepo, Cache: s.cache}, limiter), middleware.AdminAuth(adminKey), limiter)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	listing := testutil.Listing(t, db, "TST", "100")
	return &exchange{t: t, db: db, engine: engine, market: marketSvc, manager: manager, settlements: settlements, listing: listing, bank: testutil.Bank(t, db, "client"),
		root: srv.URL, url: srv.URL + "/exchanges/1/protocol"}
}

func (x *exchange) quote(direction, price string, qty int64) {
	x.t.Helper()
	agent := testutil.Agent(x.t, x.db, "1000000", x.listing.ID, qty)
	p := testutil.Dec(price)
	if _, _, err := x.engine.SubmitOrder(&model.OrderBookEntry{
		ListingID: x.listing.ID, Direction: direction, OrderType: "limit", Price: &p,
		Quantity: qty, RemainingQuantity: qty, AgentID: &agent.ID, Status: "active",
	}); err != nil {
		x.t.Fatal(err)
	}
}

// waitSettled polls until the settlement leaves its working state, because
// settlements run in the background.
func (x *exchange) waitSettlement(reservationID uint64, want string) model.ProtocolSettlement {
	x.t.Helper()
	var s model.ProtocolSettlement
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		s = model.ProtocolSettlement{}
		x.db.Where("reservation_id = ?", reservationID).Limit(1).Find(&s)
		if s.Status == want {
			return s
		}
	}
	x.t.Fatalf("settlement = %q, want %q", s.Status, want)
	return s
}

// counterparty is the client's own server, which receives stock and payments.
type counterparty struct {
	*httptest.Server
	mu   sync.Mutex
	got  map[string]json.RawMessage
	code int
}

func newCounterparty(t *testing.T, code int) *counterparty {
	c := &counterparty{got: map[string]json.RawMessage{}, code: code}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.got[r.URL.Path] = body
		c.mu.Unlock()
		w.WriteHeader(c.code)
		_, _ = w.Write([]byte(`{"data":{"status":"accepted"}}`))
	}))
	t.Cleanup(c.Close)
	return c
}

// waitMessage polls until the last message to a path has the given type.
func (c *counterparty) waitMessage(t *testing.T, path, kind string) {
	t.Helper()
	var last struct{ Type string }
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		c.mu.Lock()
		_ = json.Unmarshal(c.got[path], &last)
		c.mu.Unlock()
		if last.Type == kind {
			return
		}
	}
	t.Errorf("last message to %s has type %q, want %q", path, last.Type, kind)
}

func (c *counterparty) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.got)
}

func (c *counterparty) received(t *testing.T, path string, into any) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := json.Unmarshal(c.got[path], into); err != nil {
		t.Fatalf("nothing usable arrived at %s: %v", path, err)
	}
}

func forReservation(id uint64) protocol.SettlementReference {
	return protocol.SettlementReference{ReservationID: &id}
}

func TestBuySettlementDeliversStockAndWaitsForPayment(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 3)
	x.quote("ask", "101", 4)
	back := newCounterparty(t, http.StatusOK)
	client := protocol.NewClient(local, x.url, x.bank.APIKey) // authenticates with X-Protocol-Key

	res, err := client.Reserve("TST", "buy", 7)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WantDecimal(t, "total cost", res.TotalCost, "704")
	if err := client.Confirm(res.ReservationID, back.URL); err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(res.ReservationID, "stock_delivered")
	var delivery protocol.ReceiveStockRequest
	back.received(t, "/receive-stock", &delivery)
	if delivery.Ticker != "TST" || delivery.Quantity != 7 || !delivery.TotalCost.Equal(testutil.Dec("704")) || delivery.Type != "delivery" {
		t.Errorf("unexpected delivery: %+v", delivery)
	}

	pay := func(key, amount string) error {
		return protocol.NewClient(local, x.url, key).SendPayment(protocol.ReceivePaymentRequest{
			SettlementReference: forReservation(res.ReservationID), Amount: testutil.Dec(amount), Currency: "USD", Type: "payment",
		})
	}
	if err := pay(testutil.Bank(t, x.db, "stranger").APIKey, "704"); err == nil {
		t.Error("another bank settled the reservation")
	}
	if err := pay(x.bank.APIKey, "1"); err == nil {
		t.Error("an underpayment was accepted")
	}
	x.waitSettlement(res.ReservationID, "stock_delivered")
	if err := pay(x.bank.APIKey, "704"); err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(res.ReservationID, "settled")
	if err := pay(x.bank.APIKey, "704"); err == nil {
		t.Error("the same payment was accepted twice")
	}
}

func TestSellerDeliversBeforeItIsPaid(t *testing.T) {
	x := newExchange(t)
	x.quote("bid", "99", 5)
	back := newCounterparty(t, http.StatusOK)
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	res, err := client.Reserve("TST", "sell", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Confirm(res.ReservationID, back.URL); err != nil {
		t.Fatal(err)
	}
	stock := protocol.ReceiveStockRequest{SettlementReference: forReservation(res.ReservationID),
		Ticker: "TST", Quantity: 4, Price: testutil.Dec("99"), TotalCost: testutil.Dec("495"), Type: "delivery"}
	if err := client.DeliverStock(stock); err == nil {
		t.Error("too little stock was accepted")
	}
	stock.Quantity = 5
	if err := protocol.NewClient(local, x.url, testutil.Bank(t, x.db, "stranger").APIKey).DeliverStock(stock); err == nil {
		t.Error("another bank settled the reservation")
	}
	x.waitSettlement(res.ReservationID, "confirming")
	if back.calls() != 0 {
		t.Error("the client was paid before it delivered")
	}
	if err := client.DeliverStock(stock); err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(res.ReservationID, "settled")
	if err := client.DeliverStock(stock); err == nil {
		t.Error("the same stock was accepted twice")
	}
	var payment protocol.ReceivePaymentRequest
	back.received(t, "/receive-payment", &payment)
	testutil.WantDecimal(t, "payment", payment.Amount, "495")
}

func TestRejectedDeliveryMarksTheSettlementFailed(t *testing.T) {
	x := newExchange(t)
	x.quote("ask", "100", 1)
	back := newCounterparty(t, http.StatusInternalServerError)
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	res, err := client.Reserve("TST", "buy", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Confirm(res.ReservationID, back.URL); err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(res.ReservationID, "settlement_failed")
}

// The callback routes are public, so they must not touch provider records.
func TestPublicCallbackCannotSettle(t *testing.T) {
	x := newExchange(t)
	id := uint64(1)
	s := model.ProtocolSettlement{ReservationID: &id, Direction: "buy", Ticker: "TST", Quantity: 1,
		Price: testutil.Dec("1"), TotalCost: testutil.Dec("1"), Status: "stock_delivered"}
	if err := x.db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	err := protocol.NewClient(local, x.root+"/protocol", "").SendPayment(protocol.ReceivePaymentRequest{
		SettlementReference: forReservation(id), Amount: testutil.Dec("1"), Currency: "USD", Type: "payment"})
	if err != nil {
		t.Fatal(err)
	}
	x.waitSettlement(id, "stock_delivered")
}

func TestProtocolRejectsUnknownKeys(t *testing.T) {
	x := newExchange(t)
	for _, key := range []string{"", "ms_wrong"} {
		if _, err := protocol.NewClient(local, x.url, key).ListStocks(); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Errorf("key %q: err = %v, want unauthorized", key, err)
		}
	}
}

func TestStandingOrderOverREST(t *testing.T) {
	x := newExchange(t)
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	limit := testutil.Dec("100")
	order, err := client.PlaceOrder(protocol.OrderRequest{Ticker: "TST", Direction: "buy", OrderType: "limit", Quantity: 10, LimitValue: &limit})
	if err != nil {
		t.Fatal(err)
	}
	x.quote("ask", "100", 4)
	got, err := client.PollOrder(order.OrderID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "partial" || got.FilledQuantity != 4 || len(got.Fills) != 1 {
		t.Errorf("unexpected order: %+v", got)
	}
	if err := client.CancelOrder(order.OrderID); err != nil {
		t.Fatal(err)
	}
}
