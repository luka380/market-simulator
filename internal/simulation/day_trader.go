package simulation

import (
	"math"
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

type DayTraderAgent struct {
	rng *rand.Rand
}

// NewDayTraderAgent creates the archetype with its own random source.
func NewDayTraderAgent(rng *rand.Rand) *DayTraderAgent {
	return &DayTraderAgent{rng: rng}
}

func (a *DayTraderAgent) Decide(agent *model.SimAgent, holdings []model.SimAgentHolding, marketData map[uint64]ListingSnapshot, fastMultiplier float64) []AgentAction {
	var actions []AgentAction

	// Build a holdings map for quick lookup
	holdingsMap := make(map[uint64]int64)
	for _, h := range holdings {
		holdingsMap[h.ListingID] = h.AvailableQuantity()
	}

	// Count unique positions
	uniquePositions := len(holdingsMap)

	// If holding too many unique positions (>15), sell some randomly
	if uniquePositions > 15 {
		count := 0
		for _, lid := range sortedIDs(holdingsMap) {
			qty := holdingsMap[lid]
			if count >= 3 {
				break
			}
			snap, ok := marketData[lid]
			if !ok || qty <= 0 {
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

	// Scale activity probability with fast multiplier
	activityThreshold := int(4.0 / fastMultiplier)
	if activityThreshold < 1 {
		activityThreshold = 1
	}

	for _, listingID := range sortedIDs(marketData) {
		snap := marketData[listingID]
		// Act on ~25% of listings, scaled by fast multiplier
		if a.rng.Intn(activityThreshold) != 0 {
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
			// But wealthy agents sometimes sell instead to distribute wealth
			if bias > 0.3 && a.rng.Float64() < float64(bias)*0.5 {
				// Wealthy: sell some holdings instead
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
			// Poor agents sometimes skip selling to preserve cash
			if bias < -0.3 && a.rng.Float64() < float64(-bias)*0.4 {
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
