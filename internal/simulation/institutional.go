package simulation

import (
	"math/rand"

	"github.com/market-simulator/internal/model"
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

func (a *InstitutionalAgent) Decide(agent *model.SimAgent, holdings []model.SimAgentHolding, marketData map[uint64]ListingSnapshot, fastMultiplier float64) []AgentAction {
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

	available := make(map[uint64]int64, len(holdings))
	for _, h := range holdings {
		available[h.ListingID] = h.AvailableQuantity()
	}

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
	// Shuffle and take first numListings
	a.rng.Shuffle(len(listingIDs), func(i, j int) {
		listingIDs[i], listingIDs[j] = listingIDs[j], listingIDs[i]
	})
	selected := listingIDs[:numListings]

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
				// Flat → random
				if a.rng.Intn(2) == 0 {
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

		// Apply wealth bias: wealthy agents shift toward selling, poor toward buying
		bias := WealthBias(agent)
		if bias > 0.2 && direction == "bid" && a.rng.Float64() < float64(bias)*0.6 {
			direction = "ask"
		} else if bias < -0.2 && direction == "ask" && a.rng.Float64() < float64(-bias)*0.6 {
			direction = "bid"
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
