package seed

import (
	"testing"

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
