package service_test

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/testutil"
)

func adminService(db *gorm.DB) *service.AdminService {
	return service.NewAdminService(db, repository.NewSystemSettingRepository(db), repository.NewAgentRepository(db))
}

func startTotals(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := repository.NewMarketTotalRepository(db).Start(); err != nil {
		t.Fatal(err)
	}
}

func TestConservationFollowsWhatClientsBringAndTake(t *testing.T) {
	m := newMarket(t, time.Minute)
	admin := adminService(m.db)
	if _, err := admin.CheckConservation(); !errors.Is(err, service.ErrMarketNotReady) {
		t.Errorf("without agents: %v", err)
	}
	seller := testutil.Agent(t, m.db, "1000000", m.listing.ID, 20).ID
	m.quote(seller, "ask", "101", 10)
	m.quote(testutil.Agent(t, m.db, "1000000", m.listing.ID, 0).ID, "bid", "99", 10)
	startTotals(t, m.db)
	check := func(when, wantCash string, wantUnits int64) {
		t.Helper()
		report, err := admin.CheckConservation()
		if err != nil {
			t.Fatal(err)
		}
		if !report.ConservationOK {
			t.Errorf("%s: %v", when, report.Problems)
		}
		testutil.WantDecimal(t, when+": cash", report.TotalAgentCash, wantCash)
		if len(report.StocksByListing) != 1 || report.StocksByListing[0].TotalHeld != wantUnits {
			t.Errorf("%s: holdings %+v, want %d units", when, report.StocksByListing, wantUnits)
		}
	}
	check("at the start", "2000000", 20)

	if _, err := m.svc.PlaceOrder(m.bank.ID, service.PlaceOrderRequest{
		ListingID: m.listing.ID, Direction: "buy", OrderType: "market", Quantity: 3}); err != nil {
		t.Fatal(err)
	}
	check("after a client bought 3 at 101", "2000303", 17)

	if err := m.svc.Confirm(m.bank.ID, m.reserve("sell", 5).ReservationID); err != nil {
		t.Fatal(err)
	}
	check("after a client sold 5 at 99", "1999808", 22)

	m.quote(seller, "ask", "99", 2)
	check("after two agents traded", "1999808", 22)
}

func TestConservationCheckFindsWhatIsWrong(t *testing.T) {
	for name, damage := range map[string]string{
		"cash appears":    "UPDATE sim_agents SET cash_balance = cash_balance + 1 WHERE id = 1",
		"units disappear": "UPDATE sim_agent_holdings SET quantity = quantity - 1 WHERE id = 1",
		"holding lost":    "DELETE FROM sim_agent_holdings",
		"cash overlocked": "UPDATE sim_agents SET locked_cash = cash_balance + 1 WHERE id = 1",
		"units overlock":  "UPDATE sim_agent_holdings SET locked_quantity = quantity + 1 WHERE id = 1",
	} {
		t.Run(name, func(t *testing.T) {
			db := testutil.NewDB(t)
			testutil.Agent(t, db, "1000", testutil.Listing(t, db, "TST", "100").ID, 10)
			startTotals(t, db)
			if err := db.Exec(damage).Error; err != nil {
				t.Fatal(err)
			}
			report, err := adminService(db).CheckConservation()
			if err != nil || report.ConservationOK || len(report.Problems) != 1 {
				t.Errorf("report %+v, error %v", report, err)
			}
		})
	}
}
