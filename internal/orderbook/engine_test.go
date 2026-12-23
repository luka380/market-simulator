package orderbook_test

import (
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/testutil"
)

var dec = testutil.Dec

func newEngine(db *gorm.DB) *orderbook.Engine {
	return orderbook.NewEngine(db, repository.NewOrderBookRepository(db), repository.NewListingRepository(db), repository.NewAgentRepository(db))
}

type book struct {
	t       *testing.T
	db      *gorm.DB
	engine  *orderbook.Engine
	listing model.Listing
}

func newBook(t *testing.T) *book {
	db := testutil.NewDB(t)
	return &book{t: t, db: db, engine: newEngine(db), listing: testutil.Listing(t, db, "TST", "100")}
}

func (b *book) agent(cash string, qty int64) uint64 {
	b.t.Helper()
	return testutil.Agent(b.t, b.db, cash, b.listing.ID, qty).ID
}

// order builds an entry; price "" means a market order.
func (b *book) order(agentID uint64, direction, price string, qty int64) *model.OrderBookEntry {
	e := &model.OrderBookEntry{
		ListingID: b.listing.ID, Direction: direction, OrderType: "market",
		Quantity: qty, RemainingQuantity: qty, AgentID: &agentID, Status: "active",
	}
	if price != "" {
		p := dec(price)
		e.OrderType, e.Price = "limit", &p
	}
	return e
}

func (b *book) submit(e *model.OrderBookEntry) (*model.OrderBookEntry, []model.Trade) {
	b.t.Helper()
	entry, trades, err := b.engine.SubmitOrder(e)
	if err != nil {
		b.t.Fatalf("SubmitOrder(%s %s x%d): %v", e.Direction, e.OrderType, e.Quantity, err)
	}
	return entry, trades
}

func (b *book) wantAgent(id uint64, cash, lockedCash string, qty, lockedQty int64) {
	b.t.Helper()
	a := testutil.LoadAgent(b.t, b.db, id)
	h := testutil.LoadHolding(b.t, b.db, id, b.listing.ID)
	testutil.WantDecimal(b.t, "cash", a.CashBalance, cash)
	testutil.WantDecimal(b.t, "locked cash", a.LockedCash, lockedCash)
	if h.Quantity != qty || h.LockedQuantity != lockedQty {
		b.t.Errorf("holding = %d (locked %d), want %d (locked %d)", h.Quantity, h.LockedQuantity, qty, lockedQty)
	}
}

func (b *book) wantEntry(id uint64, status string, remaining int64) {
	b.t.Helper()
	e := testutil.LoadEntry(b.t, b.db, id)
	if e.Status != status || e.RemainingQuantity != remaining {
		b.t.Errorf("entry %d = %s with %d left, want %s with %d left", id, e.Status, e.RemainingQuantity, status, remaining)
	}
}

type fill struct {
	resting uint64
	price   string
	qty     int64
}

func wantFills(t *testing.T, incoming string, trades []model.Trade, want ...fill) {
	t.Helper()
	if len(trades) != len(want) {
		t.Fatalf("got %d trades %+v, want %d", len(trades), trades, len(want))
	}
	for i, w := range want {
		resting := trades[i].SellEntryID
		if incoming == "ask" {
			resting = trades[i].BuyEntryID
		}
		if resting != w.resting || trades[i].Quantity != w.qty || !trades[i].Price.Equal(dec(w.price)) {
			t.Errorf("trade %d: entry %d, %d @ %s; want entry %d, %d @ %s",
				i, resting, trades[i].Quantity, trades[i].Price, w.resting, w.qty, w.price)
		}
	}
}

func TestBuyMatchesCheapestThenOldestAsk(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 100), b.agent("10000", 0)
	expensive, _ := b.submit(b.order(seller, "ask", "101", 10))
	older, _ := b.submit(b.order(seller, "ask", "100", 10))
	newer, _ := b.submit(b.order(seller, "ask", "100", 10))

	in, trades := b.submit(b.order(buyer, "bid", "101", 25))

	wantFills(t, "bid", trades, fill{older.ID, "100", 10}, fill{newer.ID, "100", 10}, fill{expensive.ID, "101", 5})
	b.wantEntry(in.ID, "filled", 0)
	b.wantEntry(expensive.ID, "active", 5)
	b.wantAgent(buyer, "7495", "0", 25, 0)
	b.wantAgent(seller, "2505", "0", 75, 5)
}

func TestSellMatchesHighestThenOldestBid(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 100), b.agent("10000", 0)
	low, _ := b.submit(b.order(buyer, "bid", "98", 10))
	older, _ := b.submit(b.order(buyer, "bid", "99", 10))
	newer, _ := b.submit(b.order(buyer, "bid", "99", 10))

	_, trades := b.submit(b.order(seller, "ask", "98", 25))

	wantFills(t, "ask", trades, fill{older.ID, "99", 10}, fill{newer.ID, "99", 10}, fill{low.ID, "98", 5})
	b.wantEntry(low.ID, "active", 5)
	b.wantAgent(seller, "2470", "0", 75, 0)
	b.wantAgent(buyer, "7530", "490", 25, 0)
}

// Orders seeded or placed within the same timestamp still need a stable order.
func TestEqualTimestampsFallBackToInsertionOrder(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 100), b.agent("10000", 0)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var ids []uint64
	for range 5 {
		e := b.order(seller, "ask", "100", 1)
		e.CreatedAt = at
		in, _ := b.submit(e)
		ids = append(ids, in.ID)
	}
	// Rewriting the first row moves it in PostgreSQL's physical order.
	if err := b.db.Exec("UPDATE order_book_entries SET quantity = quantity WHERE id = ?", ids[0]).Error; err != nil {
		t.Fatal(err)
	}
	_, trades := b.submit(b.order(buyer, "bid", "100", 5))
	for i, tr := range trades {
		if tr.SellEntryID != ids[i] {
			t.Fatalf("fill %d hit entry %d, want %d", i, tr.SellEntryID, ids[i])
		}
	}
}

func TestLimitOrdersThatDoNotCrossRest(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 10), b.agent("1000", 0)
	ask, t1 := b.submit(b.order(seller, "ask", "101", 10))
	bid, t2 := b.submit(b.order(buyer, "bid", "99", 10))
	if len(t1)+len(t2) != 0 {
		t.Fatal("orders that do not cross must not trade")
	}
	b.wantEntry(ask.ID, "active", 10)
	b.wantEntry(bid.ID, "active", 10)
	b.wantAgent(buyer, "1000", "990", 0, 0)
	b.wantAgent(seller, "0", "0", 10, 10)
}

func TestPartialFillKeepsRemainderOnBook(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 4), b.agent("2000", 0)
	b.submit(b.order(seller, "ask", "100", 4))
	bid, trades := b.submit(b.order(buyer, "bid", "100", 10))
	if len(trades) != 1 || trades[0].Quantity != 4 {
		t.Fatalf("trades = %+v, want one of 4 units", trades)
	}
	b.wantEntry(bid.ID, "active", 6)
	b.wantAgent(buyer, "1600", "600", 4, 0)
}

func TestTradeExecutesAtRestingPriceAndReleasesTheWholeLock(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 10), b.agent("1050", 0)
	b.submit(b.order(seller, "ask", "100", 10))
	b.submit(b.order(buyer, "bid", "105", 10))
	b.wantAgent(buyer, "50", "0", 10, 0)
	b.wantAgent(seller, "1000", "0", 0, 0)
}

func TestMarketBuyWalksTheBookAndStopsWhenCashRunsOut(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 20), b.agent("1250", 0)
	a1, _ := b.submit(b.order(seller, "ask", "100", 10))
	a2, _ := b.submit(b.order(seller, "ask", "120", 10))
	_, trades := b.submit(b.order(buyer, "bid", "", 20))
	wantFills(t, "bid", trades, fill{a1.ID, "100", 10}, fill{a2.ID, "120", 2})
	b.wantAgent(buyer, "10", "0", 12, 0)
}

func TestMarketSellIsCappedByUnlockedHoldings(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 10), b.agent("10000", 0)
	b.submit(b.order(seller, "ask", "150", 7)) // locks 7 of the 10 units
	b.submit(b.order(buyer, "bid", "100", 10))
	_, trades := b.submit(b.order(seller, "ask", "", 10))
	if len(trades) != 1 || trades[0].Quantity != 3 {
		t.Fatalf("trades = %+v, want one of 3 units", trades)
	}
	b.wantAgent(seller, "300", "0", 7, 7)
}

// An agent's market order reserves nothing, so no part of it may stay on the
// book: a resting remainder would promise cash or shares the agent can spend
// elsewhere.
func TestAgentMarketOrderLeavesNothingResting(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 10), b.agent("1000", 0)

	empty, trades := b.submit(b.order(buyer, "bid", "", 5))
	if len(trades) != 0 {
		t.Fatalf("empty book produced trades: %+v", trades)
	}
	b.wantEntry(empty.ID, "cancelled", 5)

	b.submit(b.order(buyer, "bid", "100", 2))
	partial, trades := b.submit(b.order(seller, "ask", "", 6))
	if len(trades) != 1 || trades[0].Quantity != 2 {
		t.Fatalf("trades = %+v, want one of 2 units", trades)
	}
	b.wantEntry(partial.ID, "cancelled", 4)
	b.wantAgent(seller, "200", "0", 8, 0)
}

func TestCancelledAgentOrderReleasesItsLock(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 10), b.agent("1000", 0)
	bid, _ := b.submit(b.order(buyer, "bid", "100", 10))
	b.submit(b.order(seller, "ask", "100", 4))
	ask, _ := b.submit(b.order(seller, "ask", "110", 6))
	for _, e := range []*model.OrderBookEntry{bid, ask} {
		stored := testutil.LoadEntry(t, b.db, e.ID)
		if err := b.db.Transaction(func(tx *gorm.DB) error { return b.engine.UnlockAgentOrder(tx, &stored) }); err != nil {
			t.Fatal(err)
		}
	}
	b.wantAgent(buyer, "600", "0", 4, 0)
	b.wantAgent(seller, "400", "0", 6, 0)
}

func TestAllOrNoneWaitsUntilItCanFillCompletely(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 100), b.agent("10000", 0)
	b.submit(b.order(seller, "ask", "100", 6))
	aon := b.order(buyer, "bid", "100", 10)
	aon.AllOrNone = true
	in, trades := b.submit(aon)
	if len(trades) != 0 {
		t.Fatalf("all-or-none order filled partially: %+v", trades)
	}
	b.wantEntry(in.ID, "active", 10)

	// A smaller sell must pass over it; one that covers it fills it.
	if _, trades = b.submit(b.order(seller, "ask", "100", 9)); len(trades) != 0 {
		t.Fatalf("resting all-or-none order filled partially: %+v", trades)
	}
	_, trades = b.submit(b.order(seller, "ask", "100", 10))
	wantFills(t, "ask", trades, fill{in.ID, "100", 10})
}

// A resting all-or-none order that is too big to take part is not liquidity.
func TestAllOrNoneIgnoresLiquidityItCannotTake(t *testing.T) {
	b := newBook(t)
	seller, buyer := b.agent("0", 100), b.agent("10000", 0)
	big := b.order(seller, "ask", "100", 50)
	big.AllOrNone = true
	b.submit(big)
	b.submit(b.order(seller, "ask", "100", 4))
	aon := b.order(buyer, "bid", "100", 10)
	aon.AllOrNone = true
	in, trades := b.submit(aon)
	if len(trades) != 0 {
		t.Fatalf("all-or-none order filled partially: %+v", trades)
	}
	b.wantEntry(in.ID, "active", 10)
}

// ---------------------------------------------------------------------------
// Bank orders
// ---------------------------------------------------------------------------

// bankOrder stores a bank's order and returns its book entry, not yet submitted.
func (b *book) bankOrder(direction, price string, qty int64) (*model.OrderBookEntry, uint64) {
	b.t.Helper()
	bank := testutil.Bank(b.t, b.db, direction+price)
	side := map[string]string{"bid": "buy", "ask": "sell"}[direction]
	e := b.order(0, direction, price, qty)
	o := model.BankOrder{BankID: bank.ID, ListingID: b.listing.ID, Direction: side, OrderType: e.OrderType,
		Quantity: qty, LimitValue: e.Price, Status: "active"}
	if err := b.db.Create(&o).Error; err != nil {
		b.t.Fatal(err)
	}
	e.AgentID, e.BankOrderID = nil, &o.ID
	return e, o.ID
}

func (b *book) wantBankOrder(id uint64, status string, filled int64, fills int) {
	b.t.Helper()
	var o model.BankOrder
	var n int64
	b.db.First(&o, id)
	b.db.Model(&model.BankOrderFill{}).Where("bank_order_id = ?", id).Count(&n)
	if o.Status != status || o.FilledQuantity != filled || int(n) != fills {
		b.t.Errorf("bank order = %s, %d filled in %d fills; want %s, %d in %d", o.Status, o.FilledQuantity, n, status, filled, fills)
	}
}

func TestRestingBankOrderRecordsFillsFromAnyCounterparty(t *testing.T) {
	b := newBook(t)
	ask, askID := b.bankOrder("ask", "100", 10)
	b.submit(ask)
	b.submit(b.order(b.agent("1000", 0), "bid", "100", 4)) // an agent
	b.wantBankOrder(askID, "partial", 4, 1)

	bid, bidID := b.bankOrder("bid", "100", 6) // another bank
	b.submit(bid)
	b.wantBankOrder(askID, "filled", 10, 2)
	b.wantBankOrder(bidID, "filled", 6, 1)
}

// The unmatched remainder of an order stays on the book, and market
// orders accept any price.
func TestBankMarketOrderWaitsForLiquidity(t *testing.T) {
	b := newBook(t)
	bid, bidID := b.bankOrder("bid", "", 10)
	in, _ := b.submit(bid)
	seller := b.agent("0", 10)
	_, trades := b.submit(b.order(seller, "ask", "103", 10))
	wantFills(t, "ask", trades, fill{in.ID, "103", 10})
	b.wantBankOrder(bidID, "filled", 10, 1)
	b.wantAgent(seller, "1030", "0", 0, 0)
}

func TestTriggeredBankStopRecordsItsFill(t *testing.T) {
	b := newBook(t)
	maker := b.agent("10000", 0)
	stop, id := b.bankOrder("ask", "", 5)
	stop.OrderType = "stop"
	p := dec("100")
	stop.StopPrice = &p
	b.submit(stop)
	b.submit(b.order(maker, "bid", "99", 5))
	if trades := b.checkStops(); len(trades) != 1 {
		t.Fatalf("trades = %+v, want one", trades)
	}
	b.wantBankOrder(id, "filled", 5, 1)
}

func TestTradesUpdateTheListingAndReachTheListener(t *testing.T) {
	b := newBook(t)
	var seen []model.Trade
	b.engine.OnTrade(func(tr model.Trade) { seen = append(seen, tr) })
	seller, buyer := b.agent("0", 10), b.agent("10000", 0)
	b.submit(b.order(seller, "ask", "104", 3))
	b.submit(b.order(seller, "ask", "97", 2))
	b.submit(b.order(buyer, "bid", "104", 5))
	if len(seen) != 2 {
		t.Fatalf("listener saw %d trades, want 2", len(seen))
	}
	var l model.Listing
	b.db.First(&l, b.listing.ID)
	testutil.WantDecimal(t, "price", l.Price, "104")
	testutil.WantDecimal(t, "high", l.High, "104")
	testutil.WantDecimal(t, "low", l.Low, "97")
	if l.Volume != 5 {
		t.Errorf("volume = %d, want 5", l.Volume)
	}
}

func TestAgentsDoNotTradeWithThemselves(t *testing.T) {
	b := newBook(t)
	maker, other := b.agent("10000", 10), b.agent("1000", 10)
	// The older order makes room, because both together would cross the book. One
	// that does not meet the new order stays.
	bid, _ := b.submit(b.order(maker, "bid", "100", 3))
	low, _ := b.submit(b.order(maker, "bid", "98", 1))
	own, trades := b.submit(b.order(maker, "ask", "99", 2))
	if len(trades) != 0 || own.Status != "active" {
		t.Errorf("order is %s after %d trades with its owner", own.Status, len(trades))
	}
	b.wantEntry(bid.ID, "cancelled", 3)
	b.wantEntry(low.ID, "active", 1)
	b.wantAgent(maker, "10000", "98", 10, 2)
	if _, trades = b.submit(b.order(other, "bid", "99", 2)); len(trades) != 1 {
		t.Errorf("%d trades with another agent, want 1", len(trades))
	}
	// A market order passes over the agent's own order and leaves it in the book.
	if _, trades = b.submit(b.order(maker, "ask", "", 1)); len(trades) != 0 {
		t.Errorf("a market order traded %d times with its owner", len(trades))
	}
	b.wantEntry(low.ID, "active", 1)
}

func TestPriceIsTheMiddleOfTheBook(t *testing.T) {
	b := newBook(t)
	var reported []string
	b.engine.OnPriceChange(func(changed []model.Listing) {
		for _, l := range changed {
			reported = append(reported, l.Price.String())
		}
	})
	load := func() (l model.Listing) {
		b.db.First(&l, b.listing.ID)
		return l
	}
	maker, buyer := b.agent("10000", 20), b.agent("10000", 0)
	b.submit(b.order(maker, "bid", "98", 5))
	b.submit(b.order(maker, "ask", "104", 10))
	b.submit(b.order(buyer, "bid", "104", 1))
	l := load()
	testutil.WantDecimal(t, "price", l.Price, "101")
	testutil.WantDecimal(t, "last trade", l.LastTradePrice, "104")
	testutil.WantDecimal(t, "high", l.High, "104")
	testutil.WantDecimal(t, "change", l.Change, "1")

	l.Price = dec("97")
	if err := b.engine.SetPrices([]model.Listing{l}); err != nil {
		t.Fatal(err)
	}
	l = load()
	testutil.WantDecimal(t, "price", l.Price, "97")
	testutil.WantDecimal(t, "low", l.Low, "97")
	testutil.WantDecimal(t, "high", l.High, "104")
	testutil.WantDecimal(t, "change", l.Change, "-3")
	if l.Volume != 1 || len(reported) != 1 || reported[0] != "97" {
		t.Errorf("volume %d, reported prices %v", l.Volume, reported)
	}
	for name, test := range map[string]struct{ bid, ask, want string }{
		"both sides": {"98", "104", "101"}, "no bid": {"0", "104", "104"}, "empty": {"0", "0", "104"},
	} {
		testutil.WantDecimal(t, name, orderbook.MiddlePrice(&l, dec(test.bid), dec(test.ask)), test.want)
	}
}

func TestStaleOrderCancellationSkipsFilledOrders(t *testing.T) {
	b := newBook(t)
	buyer := b.agent("1000", 0)
	bid, _ := b.submit(b.order(buyer, "bid", "100", 5))
	b.submit(b.order(b.agent("0", 5), "ask", "100", 5))
	open, _ := b.submit(b.order(buyer, "bid", "90", 5))

	if ok, err := b.engine.CancelStaleAgentOrder(b.listing.ID, bid.ID); ok || err != nil {
		t.Fatalf("filled order: cancelled=%v err=%v", ok, err)
	}
	b.wantAgent(buyer, "500", "450", 5, 0)
	if ok, err := b.engine.CancelStaleAgentOrder(b.listing.ID, open.ID); !ok || err != nil {
		t.Fatalf("open order: cancelled=%v err=%v", ok, err)
	}
	b.wantAgent(buyer, "500", "0", 5, 0)
}

// ---------------------------------------------------------------------------
// Stop orders
// ---------------------------------------------------------------------------

func (b *book) stop(agentID uint64, direction, stop, limit string, qty int64) *model.OrderBookEntry {
	e := b.order(agentID, direction, limit, qty)
	e.OrderType = "stop"
	if limit != "" {
		e.OrderType = "stop_limit"
	}
	s := dec(stop)
	e.StopPrice = &s
	return e
}

func (b *book) checkStops() []model.Trade {
	b.t.Helper()
	trades, err := b.engine.CheckAndTriggerStops(b.listing.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	return trades
}

func TestSellStopTriggersWhenThePriceFallsToIt(t *testing.T) {
	b := newBook(t)
	holder, maker := b.agent("0", 10), b.agent("100000", 100)
	b.submit(b.order(maker, "bid", "99", 10))
	b.submit(b.order(maker, "ask", "101", 10)) // market price 100
	stop, _ := b.submit(b.stop(holder, "ask", "95", "", 10))
	if trades := b.checkStops(); len(trades) != 0 {
		t.Fatalf("stop fired above its price: %+v", trades)
	}

	b.db.Model(&model.OrderBookEntry{}).Where("status = 'active' AND order_type = 'limit'").UpdateColumn("status", "cancelled")
	b.submit(b.order(maker, "bid", "94", 10))
	b.submit(b.order(maker, "ask", "96", 10)) // market price 95
	if trades := b.checkStops(); len(trades) != 1 || !trades[0].Price.Equal(dec("94")) {
		t.Fatalf("trades = %+v, want one at the best bid of 94", trades)
	}
	b.wantEntry(stop.ID, "triggered", 10)
	b.wantAgent(holder, "940", "0", 0, 0)
}

func TestBuyStopLimitBecomesALimitOrder(t *testing.T) {
	b := newBook(t)
	buyer, maker := b.agent("10000", 0), b.agent("100000", 100)
	b.submit(b.stop(buyer, "bid", "105", "106", 5))
	b.submit(b.order(maker, "bid", "106", 1))
	b.submit(b.order(maker, "ask", "108", 10)) // market price 107: triggered, limit not reached
	if trades := b.checkStops(); len(trades) != 0 {
		t.Fatalf("bought above the limit: %+v", trades)
	}
	b.wantAgent(buyer, "10000", "530", 0, 0)
	_, trades := b.submit(b.order(b.agent("0", 10), "ask", "106", 6))
	if len(trades) != 2 {
		t.Fatalf("the triggered order should trade as a normal limit order, got %+v", trades)
	}
	b.wantAgent(buyer, "9470", "0", 5, 0)
}

// A waiting stop-limit order is not on the book yet, so its limit price must
// not count as the best bid.
func TestWaitingStopLimitDoesNotMoveTheMarketPrice(t *testing.T) {
	b := newBook(t)
	maker := b.agent("100000", 100)
	b.submit(b.order(maker, "bid", "99", 1))
	b.submit(b.order(maker, "ask", "101", 1))
	b.submit(b.stop(maker, "bid", "150", "160", 1))
	got, err := b.engine.MarketPrice(b.listing.ID)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WantDecimal(t, "market price", got, "100")
}

// If one side of the book is empty, the last trade sets the price.
func TestMarketPriceWithOneEmptySideIsTheLastTradePrice(t *testing.T) {
	b := newBook(t)
	b.submit(b.order(b.agent("1000", 0), "bid", "60", 1))
	got, err := b.engine.MarketPrice(b.listing.ID)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WantDecimal(t, "market price", got, "100")
}

// ---------------------------------------------------------------------------
// Conservation
// ---------------------------------------------------------------------------

// checkInvariants verifies the guarantees of the conservation design: totals
// never change, nothing is overdrawn, and locks equal what open orders need.
func checkInvariants(t *testing.T, db *gorm.DB, wantCash decimal.Decimal, wantUnits map[uint64]int64) {
	t.Helper()
	var agents []model.SimAgent
	var holdings []model.SimAgentHolding
	var open []model.OrderBookEntry
	db.Find(&agents)
	db.Find(&holdings)
	db.Where("status = 'active' AND agent_id IS NOT NULL AND order_type = 'limit'").Find(&open)

	type key struct{ agent, listing uint64 }
	needCash, needUnits := map[uint64]decimal.Decimal{}, map[key]int64{}
	for _, e := range open {
		if e.Direction == "bid" {
			needCash[*e.AgentID] = needCash[*e.AgentID].Add(e.Price.Mul(decimal.NewFromInt(e.RemainingQuantity)))
		} else {
			needUnits[key{*e.AgentID, e.ListingID}] += e.RemainingQuantity
		}
	}

	// PostgreSQL must be exact. SQLite keeps decimals as floats, so allow a millionth.
	tolerance := decimal.Zero
	if !testutil.OnPostgres() {
		tolerance = dec("0.000001")
	}
	same := func(a, b decimal.Decimal) bool { return a.Sub(b).Abs().LessThanOrEqual(tolerance) }
	cash, units := decimal.Zero, map[uint64]int64{}
	for _, a := range agents {
		cash = cash.Add(a.CashBalance)
		if a.AvailableCash().Add(tolerance).IsNegative() {
			t.Errorf("agent %d is overdrawn: cash %s, locked %s", a.ID, a.CashBalance, a.LockedCash)
		}
		if !same(a.LockedCash, needCash[a.ID]) {
			t.Errorf("agent %d has %s locked, open bids need %s", a.ID, a.LockedCash, needCash[a.ID])
		}
	}
	for _, h := range holdings {
		units[h.ListingID] += h.Quantity
		if h.AvailableQuantity() < 0 || h.LockedQuantity != needUnits[key{h.AgentID, h.ListingID}] {
			t.Errorf("agent %d listing %d: %d held, %d locked, open asks need %d",
				h.AgentID, h.ListingID, h.Quantity, h.LockedQuantity, needUnits[key{h.AgentID, h.ListingID}])
		}
	}
	if !same(cash, wantCash) {
		t.Errorf("total cash = %s, want %s", cash, wantCash)
	}
	for id, want := range wantUnits {
		if units[id] != want {
			t.Errorf("listing %d: total units = %d, want %d", id, units[id], want)
		}
	}
}

func randomOrder(rng *rand.Rand, agents []uint64, listingID uint64) *model.OrderBookEntry {
	agentID := agents[rng.Intn(len(agents))]
	qty := int64(1 + rng.Intn(20))
	e := &model.OrderBookEntry{
		ListingID: listingID, Direction: []string{"bid", "ask"}[rng.Intn(2)], OrderType: "market",
		Quantity: qty, RemainingQuantity: qty, AgentID: &agentID, Status: "active", AllOrNone: rng.Intn(10) == 0,
	}
	if rng.Intn(4) != 0 {
		// Agents compute prices such as last*1.0005, which have many decimals.
		p := dec("100").Mul(decimal.NewFromFloat(0.98 + rng.Float64()*0.04))
		e.OrderType, e.Price = "limit", &p
	}
	return e
}

func TestRandomTradingConservesCashAndUnits(t *testing.T) {
	b := newBook(t)
	rng := rand.New(rand.NewSource(7))
	var agents []uint64
	for range 8 {
		agents = append(agents, b.agent("20000", 100))
	}
	trades := 0
	for i := range 400 {
		// Rejections for missing cash or units are part of normal operation.
		_, tr, _ := b.engine.SubmitOrder(randomOrder(rng, agents, b.listing.ID))
		trades += len(tr)
		if i%50 == 49 {
			checkInvariants(t, b.db, dec("160000"), map[uint64]int64{b.listing.ID: 800})
		}
		if t.Failed() {
			t.Fatalf("invariant broken after %d orders", i+1)
		}
	}
	if trades < 100 {
		t.Fatalf("only %d trades; the scenario does not exercise matching", trades)
	}
}

func TestConcurrentTradingConservesCashAndUnits(t *testing.T) {
	b := newBook(t)
	other := testutil.Listing(t, b.db, "OTH", "100")
	var agents []uint64
	for range 6 {
		id := b.agent("50000", 200)
		if err := b.db.Create(&model.SimAgentHolding{AgentID: id, ListingID: other.ID, Quantity: 200, AvgBuyPrice: dec("100")}).Error; err != nil {
			t.Fatal(err)
		}
		agents = append(agents, id)
	}
	var wg sync.WaitGroup
	for worker := range 6 {
		wg.Go(func() {
			rng := rand.New(rand.NewSource(int64(worker)))
			for range 40 {
				listing := []uint64{b.listing.ID, other.ID}[rng.Intn(2)]
				_, _, _ = b.engine.SubmitOrder(randomOrder(rng, agents, listing))
			}
		})
	}
	wg.Wait()
	checkInvariants(t, b.db, dec("300000"), map[uint64]int64{b.listing.ID: 1200, other.ID: 1200})
}
