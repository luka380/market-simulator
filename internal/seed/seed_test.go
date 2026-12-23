package seed

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

var seedDay = time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)

// Seeding runs on every start and must not undo what the market has done.
func TestSeedingAgainKeepsMarketPrices(t *testing.T) {
	db := testutil.NewDB(t)
	seedAll := func() {
		t.Helper()
		if _, err := SeedExchanges(db); err != nil {
			t.Fatal(err)
		}
		if _, err := SeedStocks(db, 40); err != nil {
			t.Fatal(err)
		}
		if _, err := SeedListings(db, seedDay); err != nil {
			t.Fatal(err)
		}
	}
	seedAll()
	var before model.Listing
	if err := db.First(&before).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.Listing{}).Where("id = ?", before.ID).
		UpdateColumns(map[string]any{"price": testutil.Dec("123.45"), "volume": 77}).Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&model.Listing{}).Count(&count)

	// PostgreSQL returns a changed row in a different place unless a query asks
	// for an order. The seeders' random choices must not depend on that.
	if err := db.Model(&model.Stock{}).Where("id <= 10").UpdateColumn("sector", gorm.Expr("sector")).Error; err != nil {
		t.Fatal(err)
	}

	seedAll()

	var after model.Listing
	db.First(&after, before.ID)
	testutil.WantDecimal(t, "price after a restart", after.Price, "123.45")
	if after.Volume != 77 {
		t.Errorf("volume after a restart = %d, want 77", after.Volume)
	}
	var again int64
	db.Model(&model.Listing{}).Count(&again)
	if again != count {
		t.Errorf("%d listings after a restart, want %d", again, count)
	}
}

// Contract tickers contain dates counted from today, so a restart on a later
// day must not add a second set of contracts to the market.
func TestSeedingOnALaterDayAddsNoContracts(t *testing.T) {
	db := testutil.NewDB(t)
	if _, err := SeedExchanges(db); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedStocks(db, 2); err != nil {
		t.Fatal(err)
	}
	count := func() (options, futures int64) {
		db.Model(&model.Option{}).Count(&options)
		db.Model(&model.FuturesContract{}).Count(&futures)
		return options, futures
	}
	seedOn := func(day time.Time) {
		t.Helper()
		if _, err := SeedOptions(db, 2, day); err != nil {
			t.Fatal(err)
		}
		if _, err := SeedFutures(db, 34, day); err != nil {
			t.Fatal(err)
		}
	}
	first := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	seedOn(first)
	options, futures := count()
	if options == 0 || futures == 0 {
		t.Fatal("nothing was seeded")
	}
	seedOn(first.AddDate(0, 1, 1))
	if o, f := count(); o != options || f != futures {
		t.Errorf("after a later start: %d options and %d futures, want %d and %d", o, f, options, futures)
	}
}

func TestHistoryEndsAtTheLivePrice(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 7, 0, 0, time.UTC)
	for _, price := range []float64{260, 0.0067} { // a stock and a yen in dollars
		points := generateRandomWalk(rand.New(rand.NewSource(1)), 9, price, 3, 0.005, now)
		first, last := points[0], points[len(points)-1]
		if last.Price != price || !last.Timestamp.Equal(now) {
			t.Errorf("history ends at %v on %s, want %v on %s", last.Price, last.Timestamp, price, now)
		}
		if !first.Timestamp.Equal(now.AddDate(0, 0, -3)) || first.Price == price {
			t.Errorf("history begins with %+v", first)
		}
		for i, p := range points {
			if p.ListingID != 9 || p.Low <= 0 || p.Low > p.Price || p.High < p.Price {
				t.Fatalf("point %d: %+v", i, p)
			}
			if i > 0 && (p.Timestamp.Sub(points[i-1].Timestamp) != 30*time.Minute || math.Abs(p.Price/points[i-1].Price-1) > 0.05) {
				t.Fatalf("jump between %+v and %+v", points[i-1], p)
			}
		}
	}
}

// Nobody can sell units that nobody holds, so every stock, future and currency
// pair needs holders, and its book offers on both sides.
func TestStocksStartAtTheirOwnPrices(t *testing.T) {
	db := testutil.NewDB(t)
	now := time.Now().UTC()
	if _, err := SeedExchanges(db); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedStocks(db, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedOptions(db, 5, now); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedListings(db, now); err != nil {
		t.Fatal(err)
	}
	var stocks []struct {
		ID              uint64
		Sector          string
		Lowest, Highest float64
	}
	if err := db.Raw("SELECT stocks.id, sector, MIN(price) AS lowest, MAX(price) AS highest FROM stocks JOIN listings ON security_type = 'stock' AND security_id = stocks.id GROUP BY stocks.id, sector ORDER BY stocks.id").
		Scan(&stocks).Error; err != nil {
		t.Fatal(err)
	}
	prices, sectors := make(map[string]map[float64]bool), make(map[string]int)
	for i, s := range stocks {
		if s.Lowest != s.Highest || s.Lowest <= 0 {
			t.Errorf("stock %d costs from %g to %g", s.ID, s.Lowest, s.Highest)
		}
		if prices[s.Sector] == nil {
			prices[s.Sector] = make(map[float64]bool)
		}
		prices[s.Sector][s.Lowest] = true
		sectors[s.Sector]++
		if i < 5 { // its options are written around the same price
			var strikes struct{ Low, High float64 }
			db.Raw("SELECT MIN(strike_price) AS low, MAX(strike_price) AS high FROM options WHERE stock_id = ?", s.ID).Scan(&strikes)
			if strikes.Low >= s.Lowest || strikes.High <= s.Lowest {
				t.Errorf("stock %d costs %g, its options are for %g to %g", s.ID, s.Lowest, strikes.Low, strikes.High)
			}
		}
	}
	for sector, n := range sectors {
		if len(prices[sector]) < n*9/10 {
			t.Errorf("%s: %d stocks have %d different prices", sector, n, len(prices[sector]))
		}
	}
}

func TestEveryListingCanBeTraded(t *testing.T) {
	db := testutil.NewDB(t)
	day := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	steps := []func() (int, error){
		func() (int, error) { return SeedExchanges(db) },
		func() (int, error) { return SeedStocks(db, 20) },
		func() (int, error) { return SeedFutures(db, 34, day) },
		func() (int, error) { return SeedForexPairs(db) },
		func() (int, error) { return SeedOptions(db, 2, day) },
		func() (int, error) { return SeedListings(db, seedDay) },
		func() (int, error) { return SeedAgents(db, 40) },
		func() (int, error) { return 0, SeedOrderBooks(db) },
	}
	for i, step := range steps {
		if _, err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}

	conserved := func(when string) {
		t.Helper()
		report, err := service.NewAdminService(db, nil, nil).CheckConservation()
		if err != nil || !report.ConservationOK || len(report.StocksByListing) == 0 {
			t.Errorf("%s: conservation %+v, %v", when, report, err)
		}
	}
	conserved("after the first start")

	units := func(l model.Listing) (n int64) {
		db.Model(&model.SimAgentHolding{}).Select("COALESCE(SUM(quantity), 0)").Where("listing_id = ?", l.ID).Scan(&n)
		return n
	}
	var listings []model.Listing
	db.Where("security_type <> 'option'").Order("id").Find(&listings)
	perStock := map[uint64]int64{}
	for _, l := range listings {
		n := units(l)
		if low := map[string]int64{"stock": 1, "futures": 500, "forex": 100_000}[l.SecurityType]; n < low {
			t.Errorf("%s listing %d has %d units, want at least %d", l.SecurityType, l.ID, n, low)
		}
		if l.SecurityType == "stock" {
			perStock[l.SecurityID] += n
		}
	}
	for id, n := range perStock {
		if n < 990 { // rounding loses a few units
			t.Errorf("stock %d has %d units", id, n)
		}
	}

	var locked, offered int64
	db.Model(&model.SimAgentHolding{}).Select("COALESCE(SUM(locked_quantity), 0)").Scan(&locked)
	db.Model(&model.OrderBookEntry{}).Select("COALESCE(SUM(remaining_quantity), 0)").Where("direction = 'ask'").Scan(&offered)
	if locked != offered || offered == 0 {
		t.Errorf("%d units offered, but %d locked", offered, locked)
	}
	var short int64
	db.Model(&model.SimAgentHolding{}).Where("locked_quantity > quantity").Count(&short)
	if short != 0 {
		t.Errorf("%d agents offer more than they hold", short)
	}

	// Raising the counts later adds only what is missing.
	for _, step := range []func() (int, error){
		func() (int, error) { return SeedStocks(db, 25) },
		func() (int, error) { return SeedListings(db, seedDay) },
	} {
		if _, err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := SeedAgents(db, 45); err != nil || n != 5 {
		t.Errorf("%d agents added: %v, want 5", n, err)
	}
	var agents int64
	if db.Model(&model.SimAgent{}).Count(&agents); agents != 45 {
		t.Errorf("%d agents, want 45", agents)
	}
	db.Where("security_type = 'stock'").Find(&listings)
	for _, l := range listings {
		if units(l) == 0 {
			t.Errorf("nobody holds the new listing %d", l.ID)
		}
	}
	// The new listings get order books, and those that exist are left alone.
	books := func() map[uint64]int64 {
		var rows []struct {
			ListingID uint64
			Orders    int64
		}
		db.Model(&model.OrderBookEntry{}).Select("listing_id, COUNT(*) AS orders").Group("listing_id").Scan(&rows)
		m := make(map[uint64]int64)
		for _, r := range rows {
			m[r.ListingID] = r.Orders
		}
		return m
	}
	before := books()
	if err := SeedOrderBooks(db); err != nil {
		t.Fatal(err)
	}
	after := books()
	for id, orders := range before {
		if after[id] != orders {
			t.Errorf("listing %d had %d orders and has %d", id, orders, after[id])
		}
	}
	for _, l := range listings {
		if after[l.ID] == 0 {
			t.Errorf("listing %d has no orders", l.ID)
		}
	}
	conserved("after more agents")
}

func TestExchangesOfTheWholeWorldAreSeeded(t *testing.T) {
	db := testutil.NewDB(t)
	count, err := SeedExchanges(db)
	if err != nil || count < 100 {
		t.Fatalf("%d exchanges: %v", count, err)
	}
	var exchanges []model.StockExchange
	db.Find(&exchanges)
	if len(exchanges) != count {
		t.Errorf("%d exchanges stored, want %d", len(exchanges), count)
	}
	for _, e := range exchanges {
		if _, err := time.LoadLocation(e.TimeZone); err != nil || len(e.MICCode) != 4 || len(e.Currency) != 3 || e.OpenTime >= e.CloseTime {
			t.Errorf("implausible exchange %+v: %v", e, err)
		}
	}
	byMIC := map[string]model.StockExchange{}
	for _, e := range exchanges {
		byMIC[e.MICCode] = e
	}
	if e := byMIC["XBEL"]; e.Currency != "RSD" || e.Polity != "Serbia" {
		t.Errorf("Belgrade: %+v", e)
	}
	if _, err := SeedStocks(db, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedListings(db, seedDay); err != nil {
		t.Fatal(err)
	}
	var misplaced int64
	db.Model(&model.Listing{}).Where("exchange_id = ?", byMIC["XCBT"].ID).Count(&misplaced)
	if misplaced != 0 {
		t.Errorf("%d stocks are listed on a futures exchange", misplaced)
	}
}

func TestFuturesSettleThroughoutTheNextYear(t *testing.T) {
	today := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	for _, count := range []int{5, 34, 40, 204} {
		db := testutil.NewDB(t)
		if _, err := SeedExchanges(db); err != nil {
			t.Fatal(err)
		}
		if n, err := SeedFutures(db, count, today); err != nil || n != count {
			t.Fatalf("%d of %d futures: %v", n, count, err)
		}
		var futures []model.FuturesContract
		db.Find(&futures)
		months := map[time.Month]bool{}
		for _, f := range futures {
			if !f.SettlementDate.After(today) || f.SettlementDate.After(today.AddDate(1, 0, 1)) {
				t.Errorf("%s settles on %s", f.Ticker, f.SettlementDate)
			}
			months[f.SettlementDate.Month()] = true
		}
		if len(futures) != count || len(months) != min(count, 12) {
			t.Errorf("%d futures in %d months, want %d in %d", len(futures), len(months), count, min(count, 12))
		}
	}
}
