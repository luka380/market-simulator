// Package testutil provides database and fixture helpers shared by the tests.
package testutil

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/market-simulator/internal/model"
)

// PostgresDSNEnv names the environment variable that switches the suite from
// in-memory SQLite to PostgreSQL, the database used in production.
const PostgresDSNEnv = "TEST_POSTGRES_DSN"

// OnPostgres reports whether the suite runs against PostgreSQL. SQLite has no
// exact decimal type, so tests that check sub-cent precision need this.
func OnPostgres() bool { return os.Getenv(PostgresDSNEnv) != "" }

// NewDB returns an empty, migrated database that is private to the test.
func NewDB(t testing.TB) *gorm.DB {
	t.Helper()
	cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}

	var db *gorm.DB
	var err error
	if dsn := os.Getenv(PostgresDSNEnv); dsn != "" {
		db, err = openPostgresSchema(t, dsn, cfg)
	} else {
		db, err = gorm.Open(sqlite.Open(":memory:"), cfg)
	}
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	if !OnPostgres() {
		// Every new connection to ":memory:" would open another empty database.
		sqlDB.SetMaxOpenConns(1)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(model.All()...); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	return db
}

// schemas numbers the schemas, because one test can use several databases.
var schemas atomic.Int64

// openPostgresSchema creates a schema for this test and drops it afterwards.
func openPostgresSchema(t testing.TB, dsn string, cfg *gorm.Config) (*gorm.DB, error) {
	admin, err := gorm.Open(postgres.Open(dsn), cfg)
	if err != nil {
		return nil, err
	}
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, strings.ToLower(t.Name()))
	if len(name) > 40 {
		name = name[:40]
	}
	schema := fmt.Sprintf("t%d_%d_%s", os.Getpid(), schemas.Add(1), name)
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return gorm.Open(postgres.Open(dsn+" search_path="+schema), cfg)
}

func create(t testing.TB, db *gorm.DB, value any) {
	t.Helper()
	if err := db.Create(value).Error; err != nil {
		t.Fatalf("create %T: %v", value, err)
	}
}

// Dec parses a decimal literal.
func Dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// Listing creates an exchange, a stock and its listing at the given last price.
func Listing(t testing.TB, db *gorm.DB, ticker, price string) model.Listing {
	t.Helper()
	ex := model.StockExchange{
		Name: ticker + " Exchange", Acronym: ticker, MICCode: "X" + ticker, Polity: "Testland",
		Currency: "USD", TimeZone: "UTC", OpenTime: "09:00", CloseTime: "17:00",
	}
	create(t, db, &ex)
	st := model.Stock{Ticker: ticker, Name: ticker + " Inc.", Sector: "Technology", OutstandingShares: 1000}
	create(t, db, &st)
	p := Dec(price)
	l := model.Listing{SecurityID: st.ID, SecurityType: "stock", ExchangeID: ex.ID, Price: p, High: p, Low: p}
	create(t, db, &l)
	return l
}

// Agent creates a simulated agent and, when qty > 0, its holding of a listing.
func Agent(t testing.TB, db *gorm.DB, cash string, listingID uint64, qty int64) model.SimAgent {
	t.Helper()
	a := model.SimAgent{Name: "agent", Archetype: "day_trader", CashBalance: Dec(cash), RiskTolerance: Dec("0.5")}
	create(t, db, &a)
	if qty > 0 {
		create(t, db, &model.SimAgentHolding{AgentID: a.ID, ListingID: listingID, Quantity: qty, AvgBuyPrice: Dec("100")})
	}
	return a
}

// Bank registers a bank whose API key is "ms_test_<name>".
func Bank(t testing.TB, db *gorm.DB, name string) model.Bank {
	t.Helper()
	b := model.Bank{Name: name, APIKey: "ms_test_" + name}
	create(t, db, &b)
	return b
}

// LoadAgent re-reads an agent from the database.
func LoadAgent(t testing.TB, db *gorm.DB, id uint64) model.SimAgent {
	t.Helper()
	var a model.SimAgent
	if err := db.First(&a, id).Error; err != nil {
		t.Fatalf("load agent %d: %v", id, err)
	}
	return a
}

// LoadHolding returns the agent's holding, or a zero value when there is none.
func LoadHolding(t testing.TB, db *gorm.DB, agentID, listingID uint64) model.SimAgentHolding {
	t.Helper()
	var h model.SimAgentHolding
	if err := db.Where("agent_id = ? AND listing_id = ?", agentID, listingID).Limit(1).Find(&h).Error; err != nil {
		t.Fatalf("load holding: %v", err)
	}
	return h
}

// LoadEntry re-reads an order book entry from the database.
func LoadEntry(t testing.TB, db *gorm.DB, id uint64) model.OrderBookEntry {
	t.Helper()
	var e model.OrderBookEntry
	if err := db.First(&e, id).Error; err != nil {
		t.Fatalf("load entry %d: %v", id, err)
	}
	return e
}

// Books describes everything a trade changes: balances, holdings, the order
// book, bank orders and the number of trades. Two equal texts mean that nothing
// was gained or lost in between.
func Books(t testing.TB, db *gorm.DB) string {
	t.Helper()
	var b strings.Builder
	load := func(into any) {
		if err := db.Order("id").Find(into).Error; err != nil {
			t.Fatalf("load %T: %v", into, err)
		}
	}
	var agents []model.SimAgent
	load(&agents)
	for _, a := range agents {
		fmt.Fprintf(&b, "agent %d: cash %s, locked %s\n", a.ID, a.CashBalance, a.LockedCash)
	}
	var holdings []model.SimAgentHolding
	load(&holdings)
	for _, h := range holdings {
		fmt.Fprintf(&b, "agent %d: %d of listing %d, locked %d\n", h.AgentID, h.Quantity, h.ListingID, h.LockedQuantity)
	}
	var entries []model.OrderBookEntry
	load(&entries)
	for _, e := range entries {
		fmt.Fprintf(&b, "entry %d: %s, %d left, reserved: %v\n", e.ID, e.Status, e.RemainingQuantity, e.ReservedUntil != nil)
	}
	var orders []model.BankOrder
	load(&orders)
	for _, o := range orders {
		fmt.Fprintf(&b, "bank order %d: %s, %d filled\n", o.ID, o.Status, o.FilledQuantity)
	}
	var trades int64
	db.Model(&model.Trade{}).Count(&trades)
	fmt.Fprintf(&b, "%d trades\n", trades)
	return b.String()
}

// WantDecimal fails the test when the two amounts differ.
func WantDecimal(t testing.TB, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(Dec(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

// StartTotals takes what the agents own now as what the conservation check
// expects. In a real market the seeding records it.
func StartTotals(t testing.TB, db *gorm.DB) {
	t.Helper()
	for _, sql := range []string{
		"DELETE FROM market_totals",
		"INSERT INTO market_totals (listing_id, units, cash) SELECT listing_id, SUM(quantity), 0 FROM sim_agent_holdings GROUP BY listing_id",
		"INSERT INTO market_totals (listing_id, units, cash) SELECT 0, 0, COALESCE(SUM(cash_balance), 0) FROM sim_agents",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
}
