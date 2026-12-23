package simulation

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

func resting(id, listingID uint64, side, price string, quantity, left int64) model.OrderBookEntry {
	p := dec(price)
	return model.OrderBookEntry{ID: id, ListingID: listingID, Direction: side, OrderType: "limit", Price: &p, Quantity: quantity, RemainingQuantity: left}
}

func TestMarketMakerKeepsGoodQuotesAndReplacesOthers(t *testing.T) {
	view := View{
		Agent: average("market_maker"), Holdings: holdingsOf(1, 100, 50), Market: marketOf(1, ticks(100, 100, 10)), Speed: 1, Repost: true,
		Orders: []model.OrderBookEntry{
			resting(1, 1, "bid", "99.85", 30, 30),   // where it would quote again
			resting(2, 1, "bid", "99.85", 30, 30),   // one too many
			resting(3, 1, "ask", "101", 30, 30),     // too far away
			resting(4, 1, "ask", "100.15", 30, 14),  // more than half is sold
			resting(5, 99, "ask", "100.15", 30, 30), // a listing that is closed
		},
	}
	for seed := range int64(20) {
		r := rng()
		r.Seed(seed)
		cancelled := map[uint64]bool{}
		var placed []AgentAction
		for _, a := range NewMarketMakerAgent(r).Decide(view) {
			if a.Cancel != 0 {
				cancelled[a.Cancel] = true
			} else {
				placed = append(placed, a)
			}
		}
		if !cancelled[3] || !cancelled[4] || cancelled[5] || !cancelled[1] && !cancelled[2] {
			t.Fatalf("seed %d: cancelled %v", seed, cancelled)
		}
		bids, asks := 0, 0
		for _, a := range placed {
			if a.Direction == "bid" {
				bids++
			} else {
				asks++
			}
		}
		// The first bid is only replaced when the opinion about the price moved.
		if wantBids := 0; cancelled[1] && cancelled[2] {
			wantBids = 1
			if bids != wantBids {
				t.Fatalf("seed %d: %d bids placed", seed, bids)
			}
		} else if bids != wantBids {
			t.Fatalf("seed %d: a second bid was placed", seed)
		}
		if asks != 1 {
			t.Fatalf("seed %d: %d asks placed, want 1", seed, asks)
		}
	}
}

func TestMarketMakerMovesTowardsTheFairValue(t *testing.T) {
	middle := func(fair string) decimal.Decimal {
		market := marketOf(1, ticks(100, 100, 10))
		snap := market[1]
		snap.FairValue = dec(fair)
		market[1] = snap
		sum := decimal.Zero
		for _, a := range NewMarketMakerAgent(rng()).Decide(View{Agent: average("market_maker"), Holdings: holdingsOf(1, 100, 0), Market: market, Speed: 1, Repost: true}) {
			sum = sum.Add(a.Price)
		}
		return sum.Div(decimal.NewFromInt(2))
	}
	wantBetween(t, "middle below the fair value", middle("110"), "101.9", "102.1")
	wantBetween(t, "middle above the fair value", middle("90"), "97.9", "98.1")
}

func TestMarketMakerSpreadFollowsLiquidity(t *testing.T) {
	spread := func(liquidity string) decimal.Decimal {
		return quoteSpread(&ListingSnapshot{Liquidity: liquidity}, dec("100"), 1)
	}
	if high, medium, low := spread("high"), spread("medium"), spread("low"); !high.LessThan(medium) || !medium.LessThan(low) {
		t.Errorf("spreads: high %s, medium %s, low %s", high, medium, low)
	}
}

func TestTradersPreferTheirKindsOfSecurities(t *testing.T) {
	market := marketOf(4000, ticks(95, 100, 40))
	kinds := []string{"stock", "forex", "futures", "option"}
	for id, snap := range market {
		snap.SecurityType = kinds[id%4]
		if snap.SecurityType == "forex" {
			snap.Liquidity = "high"
		}
		market[id] = snap
	}
	count := func(a Agent, name string, rounds int) map[string]int {
		byKind := map[string]int{}
		for range rounds {
			agent := average(name)
			for _, action := range a.Decide(View{Agent: agent, Holdings: holdingsOf(4000, 1000, 0)[:15], Market: market, Speed: 1}) {
				byKind[market[action.ListingID].SecurityType]++
			}
		}
		return byKind
	}
	if got := count(NewDayTraderAgent(rng()), "day_trader", 5); got["stock"] < 2*got["futures"] || got["forex"] < 2*got["futures"] || got["futures"] < got["option"] {
		t.Errorf("day trader: %v, want mostly stocks and currencies", got)
	}
	// Without units to sell, institutions act only where the price has fallen.
	for id, snap := range market {
		snap.PriceTicks = ticks(105, 100, 40)
		market[id] = snap
	}
	if got := count(NewInstitutionalAgent(rng()), "institutional", 3000); got["stock"] < 2*got["forex"] || got["futures"] < 2*got["forex"] || got["forex"] < 2*got["option"] {
		t.Errorf("institution: %v, want mostly stocks and futures", got)
	}
}

func TestDayTradersEndTheDayWithoutPositions(t *testing.T) {
	loop := newLoop(t)
	noon := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	loop.now = func() time.Time { return noon }
	held := func() (units int64) {
		loop.db.Table("sim_agent_holdings").Joins("JOIN sim_agents ON sim_agents.id = agent_id").
			Where("archetype = 'day_trader'").Select("SUM(quantity)").Scan(&units)
		return units
	}
	loop.tick(context.Background())
	if held() == 0 {
		t.Fatal("day traders sold everything at noon")
	}
	// Somebody has to buy all of it.
	buyer := testutil.Agent(t, loop.db, "10000000", 1, 0)
	loop.db.Model(&buyer).Update("archetype", "investor")
	for id := uint64(1); id <= 4; id++ {
		p := dec("90")
		if _, _, err := loop.engine.SubmitOrder(&model.OrderBookEntry{ListingID: id, Direction: "bid", OrderType: "limit",
			Price: &p, Quantity: 5000, RemainingQuantity: 5000, AgentID: &buyer.ID, Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	loop.now = func() time.Time { return noon.Add(11*time.Hour + 40*time.Minute) }
	loop.marketTimePerTick, loop.lastTick = 0, noon.Add(11*time.Hour+39*time.Minute)
	loop.tick(context.Background())
	if n := held(); n != 0 {
		t.Errorf("day traders hold %d units 20 minutes before the end of the day", n)
	}
	var open int64
	loop.db.Model(&model.OrderBookEntry{}).Joins("JOIN sim_agents ON sim_agents.id = agent_id").
		Where("archetype = 'day_trader' AND status = 'active'").Count(&open)
	if open != 0 {
		t.Errorf("day traders still have %d open orders", open)
	}
}

// A day trader that sold everything keeps rows with zero units. They must not
// count as positions, or it would never buy again.
func TestSoldPositionsDoNotStopADayTrader(t *testing.T) {
	market := marketOf(40, ticks(95, 100, 40))
	if got := decide(NewDayTraderAgent(rng()), average("day_trader"), holdingsOf(40, 0, 0), market, 1); len(got) == 0 {
		t.Error("a day trader without positions did nothing in a rising market")
	}
}

func TestFilledQuotesAreRepostedInTheSameTick(t *testing.T) {
	loop := newLoop(t)
	loop.tick(context.Background())
	bank := testutil.Bank(t, loop.db, "bank")
	order := model.BankOrder{BankID: bank.ID, ListingID: 1, Direction: "buy", OrderType: "market", Quantity: 100000, Status: "active"}
	if err := loop.db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	// Every agent quotes, then a client buys everything on offer.
	agents, _ := loop.agentRepo.ListAll()
	m, err := loop.observe(loop.now())
	if err != nil {
		t.Fatal(err)
	}
	for i := range agents {
		loop.act(&agents[i], m, 1)
	}
	loop.repostedUntil = 0
	loop.db.Model(&model.Trade{}).Select("COALESCE(MAX(id), 0)").Scan(&loop.repostedUntil)
	loop.db.Model(&model.OrderBookEntry{}).Where("direction = 'ask' AND listing_id = 1 AND status = 'active' AND agent_id > 3").UpdateColumn("status", "cancelled")
	if _, _, err := loop.engine.SubmitOrder(&model.OrderBookEntry{ListingID: 1, Direction: "bid", OrderType: "market",
		Quantity: 100000, RemainingQuantity: 100000, BankOrderID: &order.ID, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if best, _ := loop.obRepo.Best(1, "ask"); best != nil {
		t.Fatalf("an ask at %s is left", best)
	}
	loop.db.Model(&model.OrderBookEntry{}).Where("bank_order_id = ?", order.ID).UpdateColumn("status", "cancelled")
	loop.repostQuotes(m, 1)
	if best, _ := loop.obRepo.Best(1, "ask"); best == nil {
		t.Error("nothing is on offer after the market makers renewed their quotes")
	}
}

func TestPriceFollowsTheBookWithoutTrades(t *testing.T) {
	loop := newLoop(t)
	m, err := loop.observe(loop.now())
	if err != nil {
		t.Fatal(err)
	}
	for _, order := range [][2]string{{"bid", "103"}, {"ask", "107"}} {
		p := dec(order[1])
		id := uint64(1)
		if _, _, err := loop.engine.SubmitOrder(&model.OrderBookEntry{ListingID: 1, Direction: order[0], OrderType: "limit",
			Price: &p, Quantity: 1, RemainingQuantity: 1, AgentID: &id, Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	loop.refreshPrices(m)
	testutil.WantDecimal(t, "price", m.listings[0].Price, "105")
	var stored model.Listing
	loop.db.First(&stored, 1)
	testutil.WantDecimal(t, "stored price", stored.Price, "105")
	testutil.WantDecimal(t, "price of another listing", m.listings[1].Price, "100")
}

func TestPairsAreClassifiedByTheVolumeOfTheDay(t *testing.T) {
	loop := newLoop(t)
	for i := range 14 {
		pair := model.ForexPair{Ticker: string(rune('A'+i)) + "/USD", Name: "pair", BaseCurrency: "EUR", QuoteCurrency: "USD", Liquidity: "medium", ExchangeID: 1}
		if err := loop.db.Create(&pair).Error; err != nil {
			t.Fatal(err)
		}
		if err := loop.db.Create(&model.Listing{SecurityType: "forex", SecurityID: pair.ID, ExchangeID: 1, Price: dec("1")}).Error; err != nil {
			t.Fatal(err)
		}
	}
	classes := func() (text string) {
		var pairs []model.ForexPair
		loop.db.Order("id").Find(&pairs)
		for _, p := range pairs {
			text += p.Liquidity[:1]
		}
		return text
	}
	noon := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	day := func(n int) {
		t.Helper()
		if err := loop.keepTime(noon.AddDate(0, 0, n)); err != nil {
			t.Fatal(err)
		}
	}
	day(0)
	day(1) // no currency was traded
	if got := classes(); got != "mmmmmmmmmmmmmm" {
		t.Errorf("after a day without trades: %s", got)
	}
	loop.db.Exec("UPDATE listings SET volume = 100 * security_id WHERE security_type = 'forex'")
	day(2)
	if got := classes(); got != "lllmmmmmmmmmhh" {
		t.Errorf("after a day with more and more volume: %s", got)
	}
}
