package simulation

import (
	"math/rand"

	"github.com/shopspring/decimal"
)

type InstitutionalAgent struct {
	rng       *rand.Rand
	tickCount int
}

// NewInstitutionalAgent creates the archetype with its own random source.
func NewInstitutionalAgent(rng *rand.Rand) *InstitutionalAgent {
	return &InstitutionalAgent{rng: rng}
}

// institutionalInterest: institutions prefer stocks and futures.
var institutionalInterest = interest{"stock": 1, "futures": 1, "forex": 0.4, "option": 0.05}

func (a *InstitutionalAgent) Decide(view View) []AgentAction {
	agent, marketData, fastMultiplier := view.Agent, view.Market, view.Speed
	a.tickCount++
	var actions []AgentAction

	// Only act every 5-15 ticks, scaled by fast multiplier
	interval := 5 + a.rng.Intn(11) // 5 to 15
	adjustedInterval := int(float64(interval) / fastMultiplier)
	if adjustedInterval < 1 {
		adjustedInterval = 1
	}
	if a.tickCount%adjustedInterval != 0 {
		return actions
	}

	available := view.available()

	riskScale := agent.RiskTolerance.InexactFloat64()
	if riskScale <= 0 {
		riskScale = 0.5
	}

	// Collect listing IDs for random selection
	listingIDs := sortedIDs(marketData)
	if len(listingIDs) == 0 {
		return actions
	}

	// Pick 1-3 random listings
	numListings := 1 + a.rng.Intn(3)
	if numListings > len(listingIDs) {
		numListings = len(listingIDs)
	}
	// Take the first ones that the institution cares for, in random order.
	a.rng.Shuffle(len(listingIDs), func(i, j int) {
		listingIDs[i], listingIDs[j] = listingIDs[j], listingIDs[i]
	})
	var selected []uint64
	for _, id := range listingIDs {
		if len(selected) == numListings {
			break
		}
		if snap := marketData[id]; a.rng.Float64() < institutionalInterest.in(&snap) {
			selected = append(selected, id)
		}
	}

	for _, listingID := range selected {
		snap := marketData[listingID]

		if snap.LastPrice.IsZero() {
			continue
		}

		// Determine trend direction using last 20+ ticks
		ticks := snap.PriceTicks
		var direction string
		if len(ticks) >= 20 {
			recent := ticks[len(ticks)-20:]
			first := recent[0]
			last := recent[len(recent)-1]
			if last.GreaterThan(first.Mul(decimal.NewFromFloat(1.005))) {
				// Trending up → contrarian: sell
				direction = "ask"
			} else if last.LessThan(first.Mul(decimal.NewFromFloat(0.995))) {
				// Trending down → value buy
				direction = "bid"
			} else {
				// Flat → towards the fair value, or random without one
				if fair := snap.FairValue; fair.IsPositive() && !fair.Equal(last) {
					direction = "bid"
					if fair.LessThan(last) {
						direction = "ask"
					}
				} else if a.rng.Intn(2) == 0 {
					direction = "bid"
				} else {
					direction = "ask"
				}
			}
		} else {
			// Not enough data → random
			if a.rng.Intn(2) == 0 {
				direction = "bid"
			} else {
				direction = "ask"
			}
		}

		// Apply wealth bias: much cash shifts agents toward buying, little toward selling
		bias := WealthBias(agent)
		if bias > 0.2 && direction == "ask" && a.rng.Float64() < bias*0.6 {
			direction = "bid"
		} else if bias < -0.2 && direction == "bid" && a.rng.Float64() < -bias*0.6 {
			direction = "ask"
		}

		// Large orders: 50-500 units, scaled by risk_tolerance and fast multiplier
		baseQty := int64(50 + a.rng.Intn(451)) // 50 to 500
		qty := int64(float64(baseQty) * riskScale * fastMultiplier)
		if qty < 1 {
			qty = 1
		}
		if direction == "ask" {
			if qty = min(qty, available[listingID]); qty <= 0 {
				continue // nothing to sell
			}
		}

		// Price 0.3-1.0% off market, scaled by fast multiplier
		spreadPct := (0.003 + a.rng.Float64()*0.007) * fastMultiplier
		var orderPrice decimal.Decimal
		spreadMul := decimal.NewFromFloat(spreadPct)
		if direction == "bid" {
			// Buy below market
			orderPrice = snap.LastPrice.Mul(decimal.NewFromInt(1).Sub(spreadMul))
		} else {
			// Sell above market
			orderPrice = snap.LastPrice.Mul(decimal.NewFromInt(1).Add(spreadMul))
		}

		// Only buy if agent has enough cash (price * qty < cashBalance * 0.1)
		if direction == "bid" {
			cost := orderPrice.Mul(decimal.NewFromInt(qty))
			budget := agent.AvailableCash().Mul(decimal.NewFromFloat(0.1))
			if cost.GreaterThan(budget) {
				continue
			}
		}

		actions = append(actions, AgentAction{
			ListingID: listingID,
			Direction: direction,
			OrderType: "limit",
			Price:     orderPrice,
			Quantity:  qty,
		})
	}

	return actions
}
