package seed

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

// Seeding runs on every start and must not undo what the market has done.
func TestSeedingAgainKeepsMarketPrices(t *testing.T) {
	db := testutil.NewDB(t)
	seedAll := func() {
		t.Helper()
		if _, err := LoadExchangesFromCSV(db, "no such file"); err != nil {
			t.Fatal(err)
		}
		if _, err := SeedStocks(db, 40); err != nil {
			t.Fatal(err)
		}
		if _, err := SeedListings(db); err != nil {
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
	if _, err := LoadExchangesFromCSV(db, "no such file"); err != nil {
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
		if _, err := seedOptions(db, 2, day); err != nil {
			t.Fatal(err)
		}
		if _, err := seedFutures(db, day); err != nil {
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
