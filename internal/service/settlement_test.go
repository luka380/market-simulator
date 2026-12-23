package service_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/testutil"
)

func (m *market) startSettlement(reservationID uint64) *model.ProtocolSettlement {
	m.t.Helper()
	s, err := m.svc.StartSettlement(m.bank.ID, reservationID, "http://client", time.Minute)
	if err != nil {
		m.t.Fatal(err)
	}
	return s
}

func (m *market) fail(s *model.ProtocolSettlement) error {
	_, err := m.svc.FailSettlement(s)
	return err
}

func (m *market) wantSettlement(id uint64, want string) {
	m.t.Helper()
	var s model.ProtocolSettlement
	if err := m.db.First(&s, id).Error; err != nil {
		m.t.Fatal(err)
	}
	if s.Status != want {
		m.t.Errorf("settlement = %s, want %s", s.Status, want)
	}
}

// newTwoSidedMarket has agents and another bank waiting on both sides.
func newTwoSidedMarket(t *testing.T) (m *market, maker model.Bank) {
	m = newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "50", m.listing.ID, 20).ID
	buyer := testutil.Agent(t, m.db, "5000", m.listing.ID, 0).ID
	maker = testutil.Bank(t, m.db, "maker")
	m.quote(seller, "ask", "101", 10)
	m.place(maker.ID, "sell", "limit", "102", 5)
	m.quote(buyer, "bid", "99", 10)
	m.place(maker.ID, "buy", "limit", "98", 5)
	return m, maker
}

func TestNothingTradesUntilTheSettlementEnds(t *testing.T) {
	m := newMarket(t, time.Minute)
	seller := testutil.Agent(t, m.db, "0", m.listing.ID, 10).ID
	entry := m.quote(seller, "ask", "100", 10)
	res := m.reserve("buy", 4)
	s := m.startSettlement(res.ReservationID)
	testutil.WantDecimal(t, "amount due", s.TotalCost, "400")

	m.wantStatus(res.ReservationID, "settling")
	m.wantAgent(seller, "0", "0", 10, 10)
	if e := testutil.LoadEntry(t, m.db, entry); e.Status != "reserved" || m.tradeCount() != 0 {
		t.Errorf("entry = %s with %d trades, want reserved and none", e.Status, m.tradeCount())
	}
	wantErr(t, m.svc.Cancel(m.bank.ID, res.ReservationID), "settling")
	_, err := m.svc.StartSettlement(m.bank.ID, res.ReservationID, "http://client", time.Minute)
	wantErr(t, err, "settling")

	if err := m.confirm(m.bank.ID, res.ReservationID); err != nil {
		t.Fatal(err)
	}
	m.wantStatus(res.ReservationID, "confirmed")
	m.wantSettlement(s.ID, "settled")
	m.wantAgent(seller, "400", "0", 6, 6)
	wantErr(t, m.fail(s), "confirmed")
	m.wantAgent(seller, "400", "0", 6, 6)
}

func TestFailedSettlementRestoresTheBooks(t *testing.T) {
	for _, direction := range []string{"buy", "sell"} {
		t.Run(direction, func(t *testing.T) {
			m, _ := newTwoSidedMarket(t)
			before := testutil.Books(t, m.db)
			res := m.reserve(direction, 12) // an agent's order and part of the bank's
			s := m.startSettlement(res.ReservationID)
			if err := m.fail(s); err != nil {
				t.Fatal(err)
			}
			m.wantStatus(res.ReservationID, "cancelled")
			m.wantSettlement(s.ID, "settlement_failed")
			if after := testutil.Books(t, m.db); after != before {
				t.Errorf("before:\n%safter:\n%s", before, after)
			}
			wantErr(t, m.fail(s), "cancelled")
			wantErr(t, m.confirm(m.bank.ID, res.ReservationID), "cancelled")
			if after := testutil.Books(t, m.db); after != before {
				t.Errorf("a second attempt changed the books:\n%s", after)
			}
			m.reserve(direction, 15) // everything can be traded again
		})
	}
}

func TestSettlementEndsOnlyOnce(t *testing.T) {
	outcomes := map[string]int{}
	for i := range 10 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			m, _ := newTwoSidedMarket(t)
			before := testutil.Books(t, m.db)
			res := m.reserve("buy", 12)
			s := m.startSettlement(res.ReservationID)

			start, results := make(chan struct{}), make(chan string, 8)
			for i := range cap(results) {
				go func() {
					<-start
					if i%2 == 0 && m.confirm(m.bank.ID, res.ReservationID) == nil {
						results <- "settled"
					} else if i%2 == 1 && m.fail(s) == nil {
						results <- "settlement_failed"
					} else {
						results <- ""
					}
				}()
			}
			close(start)
			var won []string
			for range cap(results) {
				if r := <-results; r != "" {
					won = append(won, r)
				}
			}
			if len(won) != 1 {
				t.Fatalf("%d attempts succeeded (%v), want exactly 1", len(won), won)
			}
			outcomes[won[0]]++
			m.wantSettlement(s.ID, won[0])
			if won[0] == "settled" {
				m.wantAgent(1, "1060", "0", 10, 0)
				if n := m.tradeCount(); n != 2 {
					t.Errorf("%d trades, want 2", n)
				}
			} else if after := testutil.Books(t, m.db); after != before {
				t.Errorf("before:\n%safter:\n%s", before, after)
			}
		})
	}
	t.Logf("outcomes: %v", outcomes)
}

func TestOverdueSettlementCanOnlyBeReleased(t *testing.T) {
	m, _ := newTwoSidedMarket(t)
	res := m.reserve("buy", 1)
	settlements := repository.NewProtocolSettlementRepository(m.db)
	if overdue, err := settlements.Overdue(); err != nil || len(overdue) != 0 {
		t.Fatalf("overdue = %v, %v; want none", overdue, err)
	}
	if _, err := m.svc.StartSettlement(m.bank.ID, res.ReservationID, "", -time.Second); err != nil {
		t.Fatal(err)
	}
	wantErr(t, m.confirm(m.bank.ID, res.ReservationID), "expired")
	if err := m.svc.ExpireReservations(); err != nil {
		t.Fatal(err)
	}
	m.wantStatus(res.ReservationID, "settling") // not a pending reservation any more
	overdue, err := settlements.Overdue()
	if err != nil || len(overdue) != 1 || *overdue[0].ReservationID != res.ReservationID {
		t.Fatalf("overdue = %v, %v; want reservation %d", overdue, err, res.ReservationID)
	}
}
