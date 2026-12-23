package contracts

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

var today = time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)

type market struct {
	db      *gorm.DB
	engine  *orderbook.Engine
	svc     *service.MarketService
	expirer *Expirer
	stock   model.Stock
	home    uint64 // the exchange of everything
}

// newMarket has one stock at 100 with all its options, and one future.
func newMarket(t *testing.T) *market {
	t.Helper()
	db := testutil.NewDB(t)
	stockListing := testutil.Listing(t, db, "TST", "100")
	engine := orderbook.NewEngine(db, repository.NewOrderBookRepository(db), repository.NewTradeRepository(db),
		repository.NewListingRepository(db), repository.NewAgentRepository(db))
	m := &market{
		db: db, engine: engine, expirer: NewExpirer(db, engine), home: stockListing.ExchangeID,
		svc: service.NewMarketService(engine, db, repository.NewReservationRepository(db), repository.NewBankOrderRepository(db), time.Minute),
	}
	db.First(&m.stock)
	for _, date := range SettlementDates(today) {
		series := NewSeries(&m.stock, 100, date, today)
		for i := range series {
			series[i].OpenInterest = int64(100 + i)
		}
		m.create(t, &series)
		for _, option := range series {
			m.list(t, "option", option.ID, option.Premium.String())
		}
	}
	future := model.FuturesContract{
		Ticker: "CLJ26", Name: "Crude Oil Futures (Apr 2026)", ContractSize: 1000, ContractUnit: "Barrel",
		SettlementDate: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), ExchangeID: m.home,
	}
	m.create(t, &future)
	m.list(t, "futures", future.ID, "70")
	return m
}

func (m *market) create(t *testing.T, value any) {
	t.Helper()
	if err := m.db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
}

func (m *market) list(t *testing.T, kind string, id uint64, price string) {
	t.Helper()
	p := testutil.Dec(price)
	m.create(t, &model.Listing{SecurityType: kind, SecurityID: id, ExchangeID: m.home, Price: p, High: p, Low: p})
}

func (m *market) expire(t *testing.T, now time.Time) int {
	t.Helper()
	ids, err := m.expirer.ExpireDue(now)
	if err != nil {
		t.Fatal(err)
	}
	return len(ids)
}

// live returns the listings of a type that can be traded, oldest first.
func (m *market) live(kind string) (listings []model.Listing) {
	m.db.Where("security_type = ? AND expired_at IS NULL", kind).Order("id").Find(&listings)
	return listings
}

func (m *market) agent(t *testing.T, cash string, listingID uint64, qty int64) model.SimAgent {
	t.Helper()
	return testutil.Agent(t, m.db, cash, listingID, qty)
}

func (m *market) order(t *testing.T, agentID, listingID uint64, side, price string, qty int64) *model.OrderBookEntry {
	t.Helper()
	p := testutil.Dec(price)
	entry := &model.OrderBookEntry{
		ListingID: listingID, AgentID: &agentID, Direction: side, OrderType: "limit", Price: &p, Quantity: qty, RemainingQuantity: qty,
	}
	if _, _, err := m.engine.SubmitOrder(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestFutureIsReplacedByTheNextYearsContract(t *testing.T) {
	m := newMarket(t)
	old := m.live("futures")[0]
	owner := m.agent(t, "0", old.ID, 10)
	bidder := m.agent(t, "1000", old.ID, 0)
	ask := m.order(t, owner.ID, old.ID, "ask", "71", 4)
	bid := m.order(t, bidder.ID, old.ID, "bid", "69", 2)

	totals := repository.NewMarketTotalRepository(m.db)
	if err := totals.Start(); err != nil {
		t.Fatal(err)
	}

	settlement := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	m.expire(t, settlement.Add(-time.Second))
	if now := m.live("futures"); len(now) != 1 || now[0].ID != old.ID {
		t.Fatal("the contract expired before its settlement date")
	}
	m.expire(t, settlement)
	live := m.live("futures")
	if len(live) != 1 || live[0].ID == old.ID {
		t.Fatalf("live futures: %+v", live)
	}
	next := live[0]
	testutil.WantDecimal(t, "price of the new contract", next.Price, "70")
	var contract model.FuturesContract
	m.db.First(&contract, next.SecurityID)
	if contract.Ticker != "CLJ27" || contract.Name != "Crude Oil Futures (Apr 2027)" || contract.ContractSize != 1000 ||
		!contract.SettlementDate.Equal(settlement.AddDate(1, 0, 0)) {
		t.Errorf("new contract: %+v", contract)
	}

	// Units and cash are where they were, and nothing is locked any more.
	if report, err := service.NewAdminService(m.db, nil, nil).CheckConservation(); err != nil || !report.ConservationOK {
		t.Errorf("conservation: %+v, %v", report, err)
	}
	if h := testutil.LoadHolding(t, m.db, owner.ID, next.ID); h.Quantity != 10 || h.LockedQuantity != 0 {
		t.Errorf("holding of the new contract: %+v", h)
	}
	if h := testutil.LoadHolding(t, m.db, owner.ID, old.ID); h.Quantity != 0 {
		t.Errorf("%d units of the expired contract left", h.Quantity)
	}
	a := testutil.LoadAgent(t, m.db, bidder.ID)
	testutil.WantDecimal(t, "cash", a.CashBalance, "1000")
	testutil.WantDecimal(t, "locked cash", a.LockedCash, "0")
	for _, entry := range []*model.OrderBookEntry{ask, bid} {
		if got := testutil.LoadEntry(t, m.db, entry.ID).Status; got != "cancelled" {
			t.Errorf("order %d is %s, want cancelled", entry.ID, got)
		}
	}

	bank := testutil.Bank(t, m.db, "bank")
	if _, err := m.svc.PlaceOrder(bank.ID, service.PlaceOrderRequest{ListingID: old.ID, Direction: "buy", OrderType: "market", Quantity: 1}); err == nil {
		t.Error("an order for the expired contract was accepted")
	}
	if n := m.expire(t, settlement); n != 0 {
		t.Errorf("%d contracts expired twice", n)
	}
	m.expire(t, settlement.AddDate(3, 0, 0)) // the market was off for years
	var latest model.FuturesContract
	m.db.Last(&latest)
	if latest.Ticker != "CLJ30" {
		t.Errorf("after a long pause: %s, want CLJ30", latest.Ticker)
	}
}

func TestOptionSeriesIsReplaced(t *testing.T) {
	m := newMarket(t)
	before := m.live("option")
	if len(before) != 11*22 {
		t.Fatalf("%d options", len(before))
	}
	holder := m.agent(t, "0", before[5].ID, 7)
	m.db.Exec("UPDATE listings SET price = 150 WHERE security_type = 'stock'")

	first := today.AddDate(0, 0, 6)
	if n := m.expire(t, first); n != 22 {
		t.Fatalf("%d options expired, want one series of 22", n)
	}
	after := m.live("option")
	if len(after) != len(before) {
		t.Fatalf("%d options, want %d as before", len(after), len(before))
	}
	created := after[len(after)-22:]
	var option, old model.Option
	m.db.First(&option, created[0].SecurityID)
	m.db.First(&old, before[0].SecurityID)
	if option.StrikePrice.String() != "145" || option.OpenInterest != 100 || old.OpenInterest != 0 {
		t.Errorf("lowest new option %+v, old open interest %d", option, old.OpenInterest)
	}
	// The other dates are 6, 12, 18, 24 and more days ahead of the new day. The
	// first free step is 30 days.
	if want := first.AddDate(0, 0, 30); !option.SettlementDate.Equal(want) {
		t.Errorf("new options expire on %s, want %s", option.SettlementDate, want)
	}
	if !strings.HasPrefix(option.Ticker, "TST260220C") {
		t.Errorf("ticker = %s", option.Ticker)
	}
	if h := testutil.LoadHolding(t, m.db, holder.ID, created[5].ID); h.Quantity != 7 {
		t.Errorf("holder has %d units of the new option, want 7", h.Quantity)
	}
}

// Whatever happens over the years, there are always as many contracts, with
// different dates that lie ahead.
func TestContractsNeverRunOut(t *testing.T) {
	m := newMarket(t)
	for day := 1; day <= 400; day += 3 {
		m.expire(t, today.AddDate(0, 0, day))
	}
	end := today.AddDate(0, 0, 400)
	if options, futures := len(m.live("option")), len(m.live("futures")); options != 11*22 || futures != 1 {
		t.Errorf("%d options and %d futures", options, futures)
	}
	var dates []time.Time
	m.db.Model(&model.Option{}).Distinct().Where("settlement_date >= ?", end).Pluck("settlement_date", &dates)
	if len(dates) != 11 {
		t.Errorf("%d different settlement dates, want 11", len(dates))
	}
}

func TestReservedContractWaitsForItsSettlement(t *testing.T) {
	m := newMarket(t)
	old := m.live("futures")[0]
	m.order(t, m.agent(t, "0", old.ID, 5).ID, old.ID, "ask", "71", 5)
	bank := testutil.Bank(t, m.db, "bank")
	res, err := m.svc.Reserve(bank.ID, old.ID, "buy", 5)
	if err != nil {
		t.Fatal(err)
	}
	settlement := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	if _, err := m.expirer.ExpireDue(settlement); err == nil {
		t.Error("no error for a contract that is reserved")
	}
	if live := m.live("futures"); len(live) != 1 || live[0].ID != old.ID {
		t.Fatal("a reserved contract expired")
	}
	if err := m.svc.Cancel(bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.expire(t, settlement)
	if live := m.live("futures"); len(live) != 1 || live[0].ID == old.ID {
		t.Error("the contract did not expire after the reservation had ended")
	}
}

func TestBankOrdersEndWithTheContract(t *testing.T) {
	m := newMarket(t)
	old := m.live("futures")[0]
	bank := testutil.Bank(t, m.db, "bank")
	limit := testutil.Dec("60")
	order, err := m.svc.PlaceOrder(bank.ID, service.PlaceOrderRequest{
		ListingID: old.ID, Direction: "buy", OrderType: "limit", Quantity: 3, LimitValue: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []uint64
	m.engine.OnOrderCancelled(func(o model.BankOrder) { events = append(events, o.ID) })
	m.expire(t, time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	got, err := m.svc.GetOrder(bank.ID, order.OrderID)
	if err != nil || got.Status != "cancelled" {
		t.Errorf("order = %+v, %v", got, err)
	}
	if len(events) != 1 || events[0] != order.OrderID {
		t.Errorf("cancelled orders reported: %v", events)
	}
}
