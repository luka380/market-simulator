package protocol_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

// A contract that ends is replaced. The units move to the new one and no cash
// changes hands.
func TestExpiredContractRollsOver(t *testing.T) {
	x := newExchange(t)
	now := time.Now().UTC()
	listing := model.Listing{SecurityType: "futures", SecurityID: 5, ExchangeID: 1, Price: testutil.Dec("70")}
	for _, row := range []any{
		&model.FuturesContract{ID: 5, Ticker: "CLF26", Name: "Crude Oil Futures (Jan 2026)", ContractSize: 1, ContractUnit: "u", ExchangeID: 1, SettlementDate: now.Add(-time.Hour)}, &listing,
	} {
		if err := x.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	agent := testutil.Agent(t, x.db, "500", listing.ID, 8)
	testutil.StartTotals(t, x.db)
	if _, err := contracts.NewExpirer(x.db, x.engine).ExpireDue(now); err != nil {
		t.Fatal(err)
	}
	_, body := x.send("GET", fmt.Sprintf("/api/market/listings/%d", listing.ID), "X-API-Key", x.bank.APIKey, "")
	if !strings.Contains(body, `"expired_at"`) {
		t.Errorf("the old listing: %s", body)
	}
	var next model.Listing
	x.db.Where("security_type = 'futures' AND expired_at IS NULL").First(&next)
	if h := testutil.LoadHolding(t, x.db, agent.ID, next.ID); next.ID == 0 || h.Quantity != 8 {
		t.Errorf("the agent holds %d units of listing %d, want 8", h.Quantity, next.ID)
	}
	testutil.WantDecimal(t, "cash", testutil.LoadAgent(t, x.db, agent.ID).CashBalance, "500")
	if _, body := x.send("GET", "/api/admin/conservation-check", "X-Admin-Key", adminKey, ""); !strings.Contains(body, `"conservation_ok":true`) {
		t.Errorf("conservation: %s", body)
	}
}
