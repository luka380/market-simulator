package simulation

import (
	"math"
	"math/rand"

	"github.com/shopspring/decimal"
)

type DayTraderAgent struct {
	rng *rand.Rand
}

// NewDayTraderAgent creates the archetype with its own random source.
func NewDayTraderAgent(rng *rand.Rand) *DayTraderAgent {
	return &DayTraderAgent{rng: rng}
}

// dayTraderInterest: day traders deal mostly in stocks and currencies.
var dayTraderInterest = interest{"stock": 1, "forex": 1, "futures": 0.4, "option": 0.15}

// CloseOut ends all positions of a day trader in listings whose trading day ends
// soon. It cancels the open orders there and sells everything at market price.
func (a *DayTraderAgent) CloseOut(view View) []AgentAction {
	var actions []AgentAction
	units := view.available()
	for _, o := range view.Orders {
		if !view.Market[o.ListingID].Closing {
			continue
		}
		actions = append(actions, AgentAction{ListingID: o.ListingID, Cancel: o.ID})
		if o.Direction == "ask" {
			units[o.ListingID] += o.RemainingQuantity
		}
	}
	for _, id := range sortedIDs(units) {
		if units[id] > 0 && view.Market[id].Closing {
			actions = append(actions, AgentAction{ListingID: id, Direction: "ask", OrderType: "market", Quantity: units[id]})
		}
	}
	return actions
}

func (a *DayTraderAgent) Decide(view View) []AgentAction {
	var actions []AgentAction
	agent, marketData, fastMultiplier := view.Agent, view.Market, view.Speed
	holdingsMap := view.available()

	uniquePositions := 0
	for _, qty := range holdingsMap {
		if qty > 0 {
			uniquePositions++
		}
	}

	// If holding too many unique positions (>15), sell some
	if uniquePositions > 15 {
		count := 0
		for _, lid := range sortedIDs(holdingsMap) {
			qty := holdingsMap[lid]
			if count >= 3 {
				break
			}
			snap, ok := marketData[lid]
			if !ok || qty <= 0 || snap.Closing {
				continue
			}
			sellPrice := snap.LastPrice.Mul(decimal.NewFromFloat(0.999))
			sellQty := qty / 2
			if sellQty < 1 {
				sellQty = 1
			}
			actions = append(actions, AgentAction{
				ListingID: lid,
				Direction: "ask",
				OrderType: "limit",
				Price:     sellPrice,
				Quantity:  sellQty,
			})
			count++
		}
		return actions
	}

	riskScale := agent.RiskTolerance.InexactFloat64()
	if riskScale <= 0 {
		riskScale = 0.5
	}

	// Act on ~25% of listings, scaled by the fast multiplier up to 95%
	activity := min(0.25*fastMultiplier, 0.95)

	for _, listingID := range sortedIDs(marketData) {
		snap := marketData[listingID]
		if a.rng.Float64() >= activity*dayTraderInterest.in(&snap) || snap.Closing {
			continue
		}

		ticks := snap.PriceTicks
		if len(ticks) < 2 {
			continue
		}

		// Calculate average of last 5-10 prices
		lookback := 5 + a.rng.Intn(6) // 5 to 10
		if lookback > len(ticks) {
			lookback = len(ticks)
		}
		recentTicks := ticks[len(ticks)-lookback:]
		sum := decimal.Zero
		for _, p := range recentTicks {
			sum = sum.Add(p)
		}
		avg := sum.Div(decimal.NewFromInt(int64(len(recentTicks))))

		lastPrice := snap.LastPrice
		if lastPrice.IsZero() {
			continue
		}

		bias := WealthBias(agent)

		if lastPrice.GreaterThan(avg) {
			// Trending up: normally buy
			// But agents with little cash sometimes sell instead to get some
			if bias < -0.3 && a.rng.Float64() < -bias*0.5 {
				held := holdingsMap[listingID]
				if held > 0 {
					sellQty := int64(math.Min(float64(held), float64(5)*fastMultiplier))
					if sellQty > 0 {
						actions = append(actions, AgentAction{
							ListingID: listingID, Direction: "ask", OrderType: "market", Quantity: sellQty,
						})
					}
				}
				continue
			}
			// Trending up: buy limit, offset scaled by fast multiplier
			buyOffset := 1.0 + 0.001*fastMultiplier
			buyPrice := lastPrice.Mul(decimal.NewFromFloat(buyOffset))
			// qty 1-20, scaled by risk_tolerance and fast multiplier
			baseQty := int64(1 + a.rng.Intn(20))
			qty := int64(float64(baseQty) * riskScale * fastMultiplier)
			if qty < 1 {
				qty = 1
			}
			// 30% chance of market order for instant execution
			orderType := "limit"
			if a.rng.Intn(10) < 3 {
				orderType = "market"
			}

			actions = append(actions, AgentAction{
				ListingID: listingID,
				Direction: "bid",
				OrderType: orderType,
				Price:     buyPrice,
				Quantity:  qty,
			})
		} else if lastPrice.LessThan(avg) {
			// Trending down: sell if holding
			// Agents with much cash sometimes keep their units, they need no more
			if bias > 0.3 && a.rng.Float64() < bias*0.4 {
				continue
			}
			held := holdingsMap[listingID]
			if held <= 0 {
				continue
			}
			sellOffset := 1.0 - 0.001*fastMultiplier
			sellPrice := lastPrice.Mul(decimal.NewFromFloat(sellOffset))
			sellQty := held
			if sellQty > int64(float64(20)*fastMultiplier) {
				sellQty = int64(float64(20) * fastMultiplier)
			}
			// 30% chance of market order for instant execution
			orderType := "limit"
			if a.rng.Intn(10) < 3 {
				orderType = "market"
			}

			actions = append(actions, AgentAction{
				ListingID: listingID,
				Direction: "ask",
				OrderType: orderType,
				Price:     sellPrice,
				Quantity:  sellQty,
			})
		}
	}

	return actions
}
