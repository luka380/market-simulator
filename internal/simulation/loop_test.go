package simulation

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/testutil"
)

// newLoop builds a small market: 4 listings and 3 agents of every archetype.
func newLoop(t *testing.T) *SimulationLoop {
	t.Helper()
	db := testutil.NewDB(t)
	listings := repository.NewListingRepository(db)
	agents := repository.NewAgentRepository(db)
	ob := repository.NewOrderBookRepository(db)
	engine := orderbook.NewEngine(db, ob, listings, agents)

	var ids []uint64
	for _, ticker := range []string{"AAA", "BBB", "CCC", "DDD"} {
		ids = append(ids, testutil.Listing(t, db, ticker, "100").ID)
	}
	r := rand.New(rand.NewSource(1))
	impls := map[string]Agent{
		"market_maker": NewMarketMakerAgent(r), "day_trader": NewDayTraderAgent(r),
		"institutional": NewInstitutionalAgent(r), "trend_follower": NewTrendFollowerAgent(r),
	}
	for _, archetype := range []string{"market_maker", "day_trader", "institutional", "trend_follower"} {
		for range 3 {
			a := model.SimAgent{Name: archetype, Archetype: archetype, CashBalance: dec("1000000"), RiskTolerance: dec("0.5")}
			if err := db.Create(&a).Error; err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if err := db.Create(&model.SimAgentHolding{AgentID: a.ID, ListingID: id, Quantity: 500, AvgBuyPrice: dec("100")}).Error; err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return NewSimulationLoop(engine, db, NewPriceWriter(nil), impls, time.Second, 5*time.Minute, contracts.NewExpirer(db, engine), r, time.Now)
}

func TestTicksTradeAndConserveCashAndUnits(t *testing.T) {
	loop := newLoop(t)
	if err := loop.settingRepo.Set("fast_mode_multiplier", "5"); err != nil { // all agents act every tick
		t.Fatal(err)
	}
	for range 40 {
		loop.tick(context.Background())
	}

	var trades int64
	loop.db.Model(&model.Trade{}).Count(&trades)
	if trades < 50 {
		t.Errorf("%d trades in 40 ticks, want an active market", trades)
	}
	var listings []model.Listing
	loop.db.Find(&listings)
	moved := 0
	for _, l := range listings {
		if !l.Price.Equal(dec("100")) {
			moved++
		}
		var units int64
		loop.db.Model(&model.SimAgentHolding{}).Where("listing_id = ?", l.ID).Select("SUM(quantity)").Scan(&units)
		if units != 12*500 {
			t.Errorf("listing %d: %d units, want %d", l.ID, units, 12*500)
		}
	}
	if moved == 0 {
		t.Error("no price moved")
	}

	tolerance := decimal.Zero
	if !testutil.OnPostgres() {
		tolerance = dec("0.00001") // SQLite stores decimals as floats
	}
	total := decimal.Zero
	var agents []model.SimAgent
	loop.db.Find(&agents)
	for _, a := range agents {
		total = total.Add(a.CashBalance)
		if a.AvailableCash().Add(tolerance).IsNegative() || a.LockedCash.Add(tolerance).IsNegative() {
			t.Errorf("agent %d: cash %s, locked %s", a.ID, a.CashBalance, a.LockedCash)
		}
	}
	if total.Sub(dec("12000000")).Abs().GreaterThan(tolerance) {
		t.Errorf("total cash = %s, want 12000000", total)
	}
	var broken int64
	loop.db.Model(&model.SimAgentHolding{}).Where("locked_quantity < 0 OR locked_quantity > quantity").Count(&broken)
	if broken != 0 {
		t.Errorf("%d holdings have impossible locks", broken)
	}
}

func TestStaleAgentOrdersAreCancelledAndUnlocked(t *testing.T) {
	loop := newLoop(t)
	agent := testutil.Agent(t, loop.db, "1000", 1, 10)
	submit := func(direction, price string, age time.Duration) uint64 {
		p := dec(price)
		e, _, err := loop.engine.SubmitOrder(&model.OrderBookEntry{
			ListingID: 1, Direction: direction, OrderType: "limit", Price: &p, Quantity: 5, RemainingQuantity: 5,
			AgentID: &agent.ID, Status: "active", CreatedAt: time.Now().Add(-age),
		})
		if err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	oldBid, oldAsk := submit("bid", "90", 30*time.Minute), submit("ask", "110", 30*time.Minute)
	fresh := submit("bid", "80", 0)
	trader := agent
	agent = testutil.Agent(t, loop.db, "1000", 1, 0)
	loop.db.Model(&agent).Update("archetype", "institutional")
	patient, veryOld := submit("bid", "80", 30*time.Minute), submit("bid", "80", 2*time.Hour)
	agent = trader
	loop.cleanupStaleAgentOrders(5 * time.Minute)

	for id, want := range map[uint64]string{oldBid: "cancelled", oldAsk: "cancelled", fresh: "active", patient: "active", veryOld: "cancelled"} {
		if got := testutil.LoadEntry(t, loop.db, id).Status; got != want {
			t.Errorf("entry %d = %s, want %s", id, got, want)
		}
	}
	testutil.WantDecimal(t, "locked cash", testutil.LoadAgent(t, loop.db, agent.ID).LockedCash, "400")
	if h := testutil.LoadHolding(t, loop.db, agent.ID, 1); h.LockedQuantity != 0 {
		t.Errorf("locked units = %d, want 0", h.LockedQuantity)
	}
}

func TestClosedExchangesDoNotTrade(t *testing.T) {
	loop := newLoop(t)
	if err := loop.settingRepo.Set("exchange_hours_enabled", "true"); err != nil {
		t.Fatal(err)
	}
	// Opening and closing at the same minute is a session of zero length.
	loop.db.Model(&model.StockExchange{}).Where("1 = 1").Updates(map[string]any{"open_time": "00:00", "close_time": "00:00"})
	for range 5 {
		loop.tick(context.Background())
	}
	var orders int64
	loop.db.Model(&model.OrderBookEntry{}).Count(&orders)
	if orders != 0 {
		t.Errorf("%d orders were placed on closed exchanges", orders)
	}
}

func TestTickIntervalFollowsTheAdminSetting(t *testing.T) {
	loop := newLoop(t)
	if got := loop.configuredInterval(); got != time.Second {
		t.Errorf("without a setting: %s, want 1s", got)
	}
	if err := loop.settingRepo.Set("simulation_tick_seconds", "7"); err != nil {
		t.Fatal(err)
	}
	if got := loop.configuredInterval(); got != 7*time.Second {
		t.Errorf("with the setting: %s, want 7s", got)
	}
}

// A price point covers the time since the previous one, because candles add up
// the volumes of their points and take the extremes of their prices.
func TestPricePointsCoverOnlyTheTimeSinceTheLastOnes(t *testing.T) {
	loop := newLoop(t)
	var listings []model.Listing
	loop.db.Order("id").Find(&listings)
	traded, quiet := listings[0], listings[1]
	trade := func(price string, qty int64) {
		order := model.OrderBookEntry{ListingID: traded.ID, Direction: "bid", OrderType: "market", Quantity: qty, Status: "filled"}
		if err := loop.db.Create(&order).Error; err != nil {
			t.Fatal(err)
		}
		if err := loop.db.Create(&model.Trade{ListingID: traded.ID, BuyEntryID: order.ID, SellEntryID: order.ID,
			Price: dec(price), Quantity: qty, ExecutedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 3, 2, 9, 10, 0, 0, time.UTC)
	points := func() map[uint64][3]float64 {
		t.Helper()
		now = now.Add(15 * time.Second)
		result, err := loop.pricePoints(listings, now)
		if err != nil {
			t.Fatal(err)
		}
		byListing := make(map[uint64][3]float64)
		for _, p := range result {
			byListing[p.ListingID] = [3]float64{p.High, p.Low, float64(p.Volume)}
		}
		return byListing
	}

	trade("90", 1000) // before the loop's first look at the market
	if got, want := points()[quiet.ID], [3]float64{100, 100, 0}; got != want {
		t.Errorf("without trades: high, low, volume = %v, want %v", got, want)
	}
	trade("104", 3)
	trade("98", 4)
	got := points()
	if want := [3]float64{104, 98, 7}; got[traded.ID] != want {
		t.Errorf("high, low, volume = %v, want %v", got[traded.ID], want)
	}
	if got := points(); got[traded.ID][2] != 0 {
		t.Errorf("volume counted twice: %v", got[traded.ID])
	}
}

// A listing whose price stays the same needs few points. Its candles must be the
// same as with a point for every tick.
func TestQuietListingsAreWrittenOncePerHour(t *testing.T) {
	loop := newLoop(t)
	start := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	listing := []model.Listing{{ID: 1, Price: dec("100")}}
	var written []string
	for tick := range 3 * 240 {
		now := start.Add(time.Duration(tick) * 15 * time.Second)
		if tick == 100 { // at 9:25
			listing[0].Price = dec("101")
		}
		points, err := loop.pricePoints(listing, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range points {
			written = append(written, fmt.Sprintf("%s %g", p.Timestamp.Format("15:04:05"), p.Price))
		}
	}
	want := []string{"09:00:00 100", "09:24:45 100", "09:25:00 101", "10:00:00 101", "11:00:00 101"}
	if !slices.Equal(written, want) {
		t.Errorf("wrote %q, want %q", written, want)
	}
}

func TestBestPricesMatchTheBook(t *testing.T) {
	loop := newLoop(t)
	for range 10 {
		loop.tick(context.Background())
	}
	best, err := loop.obRepo.BestPrices()
	if err != nil {
		t.Fatal(err)
	}
	var listings []model.Listing
	loop.db.Find(&listings)
	compared := 0
	for _, l := range listings {
		bid, _ := loop.obRepo.Best(l.ID, "bid")
		ask, _ := loop.obRepo.Best(l.ID, "ask")
		for _, side := range []struct {
			name string
			one  *decimal.Decimal
			all  decimal.Decimal
		}{{"bid", bid, best[l.ID].Bid}, {"ask", ask, best[l.ID].Ask}} {
			want := decimal.Zero
			if side.one != nil {
				want = *side.one
				compared++
			}
			if !side.all.Sub(want).Abs().LessThan(dec("0.000001")) {
				t.Errorf("listing %d: best %s = %s, want %s", l.ID, side.name, side.all, want)
			}
		}
	}
	if compared == 0 {
		t.Error("the book was empty, nothing was compared")
	}
}

func TestTradingDayEndsOnceAtMidnight(t *testing.T) {
	loop := newLoop(t)
	noon := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	keep := func(now time.Time) {
		t.Helper()
		if err := loop.keepTime(now); err != nil {
			t.Fatal(err)
		}
	}
	trade := func(price string, qty int64) {
		t.Helper()
		if err := loop.engine.UpdateListingPrice(1, dec(price), qty); err != nil {
			t.Fatal(err)
		}
	}
	listing := func() model.Listing {
		var l model.Listing
		loop.db.First(&l, 1)
		return l
	}
	want := func(l model.Listing, open, high, low, price, change string, volume int64) {
		t.Helper()
		testutil.WantDecimal(t, "open", l.Open, open)
		testutil.WantDecimal(t, "high", l.High, high)
		testutil.WantDecimal(t, "low", l.Low, low)
		testutil.WantDecimal(t, "price", l.Price, price)
		testutil.WantDecimal(t, "change", l.Change, change)
		if l.Volume != volume {
			t.Errorf("volume = %d, want %d", l.Volume, volume)
		}
	}
	days := func() (rows []model.ListingDailyPrice) {
		loop.db.Where("listing_id = 1").Order("date").Find(&rows)
		return rows
	}

	keep(noon)
	trade("102", 5)
	trade("99", 7)
	trade("101", 1)
	keep(noon.Add(11 * time.Hour)) // still the same day
	want(listing(), "102", "102", "99", "101", "1", 13)
	if n := len(days()); n != 0 {
		t.Fatalf("%d days recorded before the first one ended", n)
	}

	keep(noon.Add(12 * time.Hour)) // midnight
	want(listing(), "101", "101", "101", "101", "0", 0)
	trade("103", 2)
	keep(noon.Add(13 * time.Hour)) // also what a restart on the same day does
	want(listing(), "101", "103", "101", "103", "2", 2)

	recorded := days()
	if len(recorded) != 1 || recorded[0].Date.Format(time.DateOnly) != "2026-01-02" || recorded[0].Volume != 13 {
		t.Fatalf("recorded days: %+v", recorded)
	}
	testutil.WantDecimal(t, "recorded open", recorded[0].Open, "102")
	testutil.WantDecimal(t, "recorded high", recorded[0].High, "102")
	testutil.WantDecimal(t, "recorded low", recorded[0].Low, "99")
	testutil.WantDecimal(t, "recorded close", recorded[0].Close, "101")

	keep(noon.AddDate(0, 0, 5)) // the market was off for some days
	if recorded = days(); len(recorded) != 2 || recorded[1].Date.Format(time.DateOnly) != "2026-01-03" || recorded[1].Volume != 2 {
		t.Errorf("recorded days: %+v", recorded)
	}
	var all int64
	loop.db.Model(&model.ListingDailyPrice{}).Count(&all)
	if all != 8 {
		t.Errorf("%d daily prices, want 2 days for 4 listings", all)
	}
}

// Opening hours follow the market clock, not the time on the wall.
func TestOpeningHoursFollowTheMarketClock(t *testing.T) {
	loop := newLoop(t) // its exchanges are open from 09:00 to 17:00 UTC
	if err := loop.settingRepo.Set("exchange_hours_enabled", "true"); err != nil {
		t.Fatal(err)
	}
	orders := func(now time.Time) (n int64) {
		loop.now = func() time.Time { return now }
		loop.tick(context.Background())
		loop.db.Model(&model.OrderBookEntry{}).Count(&n)
		return n
	}
	friday := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	for name, closed := range map[string]time.Time{"night": friday.Add(9 * time.Hour), "Saturday": friday.AddDate(0, 0, 1)} {
		if n := orders(closed); n != 0 {
			t.Errorf("%s: %d orders", name, n)
		}
	}
	for range 5 {
		if orders(friday) > 0 {
			return
		}
	}
	t.Error("no orders at noon on a working day")
}
