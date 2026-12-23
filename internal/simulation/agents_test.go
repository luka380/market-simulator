package simulation

import (
	"math/rand"
	"reflect"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

var dec = testutil.Dec

// ticks builds a price history that moves in a straight line.
func ticks(from, to float64, n int) []decimal.Decimal {
	out := make([]decimal.Decimal, n)
	for i := range out {
		out[i] = decimal.NewFromFloat(from + (to-from)*float64(i)/float64(n-1))
	}
	return out
}

// marketOf returns n identical listings whose last price ends the history.
func marketOf(n int, history []decimal.Decimal) map[uint64]ListingSnapshot {
	m := map[uint64]ListingSnapshot{}
	for id := uint64(1); id <= uint64(n); id++ {
		m[id] = ListingSnapshot{ListingID: id, LastPrice: history[len(history)-1], PriceTicks: history}
	}
	return m
}

func holdingsOf(n int, qty, locked int64) []model.SimAgentHolding {
	var hs []model.SimAgentHolding
	for id := uint64(1); id <= uint64(n); id++ {
		hs = append(hs, model.SimAgentHolding{AgentID: 1, ListingID: id, Quantity: qty, LockedQuantity: locked})
	}
	return hs
}

// average returns an agent with the middle wealth of its archetype, so that
// WealthBias is zero and does not influence the decision.
func average(archetype string) *model.SimAgent {
	cash := map[string]string{"market_maker": "5500000", "day_trader": "550000", "institutional": "27500000", "trend_follower": "2750000"}
	return &model.SimAgent{ID: 1, Archetype: archetype, CashBalance: dec(cash[archetype]), RiskTolerance: dec("0.5")}
}

// decide asks an agent without open orders.
func decide(a Agent, agent *model.SimAgent, holdings []model.SimAgentHolding, market map[uint64]ListingSnapshot, speed float64) []AgentAction {
	return a.Decide(View{Agent: agent, Holdings: holdings, Market: market, Speed: speed})
}

func rng() *rand.Rand { return rand.New(rand.NewSource(1)) }

func wantAll(t *testing.T, actions []AgentAction, direction string) {
	t.Helper()
	if len(actions) == 0 {
		t.Fatalf("no actions, want %ss", direction)
	}
	for _, a := range actions {
		if a.Direction != direction {
			t.Fatalf("got a %s, want only %ss: %+v", a.Direction, direction, a)
		}
	}
}

func wantBetween(t *testing.T, what string, v decimal.Decimal, lo, hi string) {
	t.Helper()
	if v.LessThan(dec(lo)) || v.GreaterThan(dec(hi)) {
		t.Errorf("%s = %s, want %s to %s", what, v, lo, hi)
	}
}

func TestMarketMakerQuotesBothSidesAroundTheLastPrice(t *testing.T) {
	actions := decide(NewMarketMakerAgent(rng()), average("market_maker"), holdingsOf(20, 100, 0), marketOf(20, ticks(100, 100, 10)), 1)
	bids, asks := 0, 0
	for _, a := range actions {
		if a.OrderType != "limit" {
			continue
		}
		if a.Direction == "bid" {
			bids++
			wantBetween(t, "bid", a.Price, "99.75", "99.95") // spread of 0.1% to 0.5%
		} else {
			asks++
			wantBetween(t, "ask", a.Price, "100.05", "100.25")
		}
	}
	if bids != 20 || asks != 20 {
		t.Errorf("%d bids and %d asks, want 20 of each", bids, asks)
	}
}

func TestMarketMakerWidensItsSpreadWithVolatility(t *testing.T) {
	spread := func(history []decimal.Decimal) decimal.Decimal {
		var bid, ask decimal.Decimal
		for _, a := range decide(NewMarketMakerAgent(rng()), average("market_maker"), holdingsOf(1, 100, 0), marketOf(1, history), 1) {
			if a.OrderType == "limit" && a.Direction == "bid" {
				bid = a.Price
			} else if a.OrderType == "limit" {
				ask = a.Price
			}
		}
		return ask.Sub(bid)
	}
	calm, wild := spread(ticks(100, 100, 10)), spread(ticks(60, 100, 10))
	if !wild.GreaterThan(calm) {
		t.Errorf("volatile spread %s is not wider than calm spread %s", wild, calm)
	}
}

// Conservation design 4.4: agents use available, not total, balances.
func TestMarketMakerQuotesOnlyWhatItCanCover(t *testing.T) {
	agent := average("market_maker")
	agent.CashBalance, agent.LockedCash = dec("1000500"), dec("1000000") // 500 available, 5 units
	for seed := range int64(50) {
		a := NewMarketMakerAgent(rand.New(rand.NewSource(seed)))
		for _, action := range decide(a, agent, holdingsOf(1, 100, 97), marketOf(1, ticks(100, 100, 10)), 1) {
			if action.Direction == "ask" && action.Quantity > 3 {
				t.Fatalf("offers %d units, only 3 are available", action.Quantity)
			}
			if action.Direction == "bid" && action.OrderType == "limit" && action.Price.Mul(decimal.NewFromInt(action.Quantity)).GreaterThan(dec("500")) {
				t.Fatalf("bids %d @ %s with 500 available", action.Quantity, action.Price)
			}
		}
	}
}

func TestDayTraderFollowsShortTermMomentum(t *testing.T) {
	a := NewDayTraderAgent(rng())
	up := decide(a, average("day_trader"), holdingsOf(10, 15, 0), marketOf(200, ticks(95, 100, 10)), 1)
	wantAll(t, up, "bid")
	for _, action := range up {
		if action.Quantity < 1 || action.Quantity > 20 {
			t.Errorf("quantity %d, want 1 to 20", action.Quantity)
		}
		wantBetween(t, "bid", action.Price, "99.7", "100.3") // within 0.3% of the price
	}
	wantAll(t, decide(a, average("day_trader"), holdingsOf(10, 15, 0), marketOf(10, ticks(105, 100, 10)), 1), "ask")
}

func TestTradersDoNotSellWhatTheyDoNotHave(t *testing.T) {
	falling := marketOf(200, ticks(120, 100, 40))
	for name, a := range map[string]Agent{
		"day_trader": NewDayTraderAgent(rng()), "trend_follower": NewTrendFollowerAgent(rng()),
	} {
		if got := decide(a, average(name), holdingsOf(10, 50, 50), falling, 1); len(got) != 0 {
			t.Errorf("%s sells units that are locked: %+v", name, got)
		}
	}
}

func TestTrendFollowerTradesMovingAverageCrossovers(t *testing.T) {
	a, agent := NewTrendFollowerAgent(rng()), average("trend_follower")
	wantAll(t, decide(a, agent, holdingsOf(200, 50, 0), marketOf(200, ticks(90, 100, 30)), 1), "bid")
	wantAll(t, decide(a, agent, holdingsOf(200, 50, 0), marketOf(200, ticks(110, 100, 30)), 1), "ask")
	if got := decide(a, agent, holdingsOf(200, 50, 0), marketOf(200, ticks(90, 100, 29)), 1); len(got) != 0 {
		t.Errorf("acted on 29 ticks, the long average needs 30: %d actions", len(got))
	}
}

// "Act on ~30% of listings, scaled by fast multiplier."
func TestTrendFollowerActsOnAboutThirtyPercentOfListings(t *testing.T) {
	market := marketOf(2000, ticks(90, 100, 30))
	for speed, want := range map[float64]int{1: 600, 2: 1200} {
		got := len(decide(NewTrendFollowerAgent(rng()), average("trend_follower"), nil, market, speed))
		if got < want-100 || got > want+100 {
			t.Errorf("speed %v: acted on %d of 2000 listings, want about %d", speed, got, want)
		}
	}
}

func TestInstitutionalPlacesLargeContrarianBlocks(t *testing.T) {
	agent := average("institutional")
	agent.RiskTolerance = dec("1")
	collect := func(history []decimal.Decimal) (out []AgentAction, active int) {
		a := NewInstitutionalAgent(rng())
		for range 300 {
			got := decide(a, agent, holdingsOf(5, 10000, 0), marketOf(5, history), 1)
			if len(got) > 0 {
				active++
			}
			out = append(out, got...)
		}
		return out, active
	}
	sells, active := collect(ticks(95, 100, 20))
	wantAll(t, sells, "ask") // sells into strength
	if active > 90 {
		t.Errorf("acted on %d of 300 ticks, want an infrequent trader", active)
	}
	for _, a := range sells {
		if a.Quantity < 50 || a.Quantity > 500 {
			t.Errorf("block of %d, want 50 to 500", a.Quantity)
		}
		wantBetween(t, "ask", a.Price, "100.3", "101") // 0.3% to 1% off the market
	}
	buys, _ := collect(ticks(105, 100, 20))
	wantAll(t, buys, "bid") // buys weakness
	for _, a := range buys {
		wantBetween(t, "bid", a.Price, "99", "99.7")
	}
}

func TestInstitutionalSellsAtMostItsAvailableHolding(t *testing.T) {
	a := NewInstitutionalAgent(rng())
	sold := false
	for range 300 {
		for _, action := range decide(a, average("institutional"), holdingsOf(1, 100, 80), marketOf(2, ticks(95, 100, 20)), 1) {
			sold = true
			if action.ListingID != 1 || action.Quantity > 20 {
				t.Fatalf("offers %d units of listing %d; it can sell 20 of listing 1", action.Quantity, action.ListingID)
			}
		}
	}
	if !sold {
		t.Error("never sold the units it has")
	}
}

func TestWealthBiasIsBoundedAndCentred(t *testing.T) {
	for cash, want := range map[string]float64{"550000": 0, "1650000": 0.5, "0": -1} {
		agent := average("day_trader")
		agent.CashBalance = dec(cash)
		if got := WealthBias(agent); got < want-1e-9 || got > want+1e-9 {
			t.Errorf("WealthBias(%s) = %v, want %v", cash, got, want)
		}
	}
	if got := WealthBias(&model.SimAgent{Archetype: "unknown", CashBalance: dec("1")}); got != 0 {
		t.Errorf("unknown archetype: bias %v, want 0", got)
	}
}

func TestSeededAgentsRepeatTheirDecisions(t *testing.T) {
	market := marketOf(300, ticks(95, 100, 40))
	for name, build := range map[string]func(*rand.Rand) Agent{
		"market_maker":   func(r *rand.Rand) Agent { return NewMarketMakerAgent(r) },
		"day_trader":     func(r *rand.Rand) Agent { return NewDayTraderAgent(r) },
		"institutional":  func(r *rand.Rand) Agent { return NewInstitutionalAgent(r) },
		"trend_follower": func(r *rand.Rand) Agent { return NewTrendFollowerAgent(r) },
	} {
		run := func() (all [][]AgentAction) {
			a := build(rng())
			for range 20 {
				all = append(all, decide(a, average(name), holdingsOf(10, 50, 0), market, 1))
			}
			return all
		}
		if !reflect.DeepEqual(run(), run()) {
			t.Errorf("%s: the same seed gave different decisions", name)
		}
	}
}

// Cash returns to the average only if those who have much of it spend it. So
// with the same random choices, an agent with much cash has to buy more and sell
// less than one with little.
func TestWealthSteersCashTowardsTheAverage(t *testing.T) {
	for name, build := range map[string]func(*rand.Rand) Agent{
		"market_maker":   func(r *rand.Rand) Agent { return NewMarketMakerAgent(r) },
		"day_trader":     func(r *rand.Rand) Agent { return NewDayTraderAgent(r) },
		"institutional":  func(r *rand.Rand) Agent { return NewInstitutionalAgent(r) },
		"trend_follower": func(r *rand.Rand) Agent { return NewTrendFollowerAgent(r) },
	} {
		t.Run(name, func(t *testing.T) {
			// Half of the listings rise and half fall.
			market := map[uint64]ListingSnapshot{}
			var holdings []model.SimAgentHolding
			for id := uint64(1); id <= 10; id++ {
				prices := ticks(95, 100, 40)
				if id%2 == 0 {
					prices = ticks(105, 100, 40)
				}
				market[id] = ListingSnapshot{ListingID: id, LastPrice: prices[len(prices)-1], PriceTicks: prices}
				holdings = append(holdings, model.SimAgentHolding{ListingID: id, Quantity: 1000})
			}
			units := func(factor string) (bought, sold int64) {
				agent := average(name)
				agent.CashBalance = agent.CashBalance.Mul(dec(factor))
				impl := build(rng())
				for range 2000 {
					for _, a := range decide(impl, agent, holdings, market, 1) {
						if a.Direction == "bid" {
							bought += a.Quantity
						} else {
							sold += a.Quantity
						}
					}
				}
				return bought, sold
			}
			richBuys, richSells := units("3")
			poorBuys, poorSells := units("0.33")
			if richBuys <= poorBuys || richSells >= poorSells {
				t.Errorf("much cash: %d bought, %d sold; little cash: %d bought, %d sold", richBuys, richSells, poorBuys, poorSells)
			}
		})
	}
}
