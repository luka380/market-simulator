package simulation

import (
	"math"
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

// MarketMakerAgent posts two-sided limit orders (bid + ask) around the last
// traded price for every listing the agent holds a position in.
type MarketMakerAgent struct{}

// Decide implements the Agent interface for the market-maker archetype.
func (a *MarketMakerAgent) Decide(
	agent *model.SimAgent,
	holdings []model.SimAgentHolding,
	marketData map[uint64]ListingSnapshot,
	fastMultiplier float64,
) []AgentAction {
	var actions []AgentAction

	for _, h := range holdings {
		snap, ok := marketData[h.ListingID]
		if !ok {
			continue
		}

		if snap.LastPrice.IsZero() || snap.LastPrice.IsNegative() {
			continue
		}

		// Calculate spread as a fraction of the last price, widened by volatility.
		vol := stddev(snap.PriceTicks)
		baseSpread := snap.LastPrice.Mul(decimal.NewFromFloat(0.003 * fastMultiplier)) // 0.3 % base, scaled
		if !snap.LastPrice.IsZero() {
			volAdj := decimal.NewFromFloat(1).Add(vol.Div(snap.LastPrice))
			baseSpread = baseSpread.Mul(volAdj)
		}

		// Clamp base spread between 0.1 % and 0.5 % of last price.
		minSpread := snap.LastPrice.Mul(decimal.NewFromFloat(0.001))
		maxSpread := snap.LastPrice.Mul(decimal.NewFromFloat(0.005 * fastMultiplier))
		if baseSpread.LessThan(minSpread) {
			baseSpread = minSpread
		}
		if baseSpread.GreaterThan(maxSpread) {
			baseSpread = maxSpread
		}

		half := baseSpread.Div(decimal.NewFromInt(2))
		bidPrice := snap.LastPrice.Sub(half)
		askPrice := snap.LastPrice.Add(half)

		// Quantity scaled by risk tolerance and fast multiplier
		rt, _ := agent.RiskTolerance.Float64()
		qty := int64(float64(10+int(rt*40)) * fastMultiplier)
		if qty <= 0 {
			qty = 1
		}

		// Basic cash check for the bid side.
		bidCost := bidPrice.Mul(decimal.NewFromInt(qty))
		if agent.AvailableCash().LessThan(bidCost) {
			// Reduce quantity to what cash allows, at minimum 1.
			if bidPrice.IsPositive() {
				maxQty := agent.AvailableCash().Div(bidPrice).IntPart()
				if maxQty <= 0 {
					continue // cannot afford even one unit
				}
				qty = maxQty
			} else {
				continue
			}
		}

		// Check available holdings for the ask side.
		var availableQty int64
		for _, holding := range holdings {
			if holding.ListingID == h.ListingID {
				availableQty = holding.AvailableQuantity()
				break
			}
		}
		askQty := qty
		if askQty > availableQty {
			askQty = availableQty
		}
		if askQty <= 0 {
			// Only post the bid
			actions = append(actions, AgentAction{ListingID: h.ListingID, Direction: "bid", OrderType: "limit", Price: bidPrice, Quantity: qty})
			continue
		}

		// 15% chance: place a market order to cross the spread and create a trade
		if rand.Intn(100) < 15 {
			crossQty := int64(1 + rand.Intn(5))
			if rand.Intn(2) == 0 {
				// Market buy — crosses the ask
				actions = append(actions, AgentAction{
					ListingID: h.ListingID,
					Direction: "bid",
					OrderType: "market",
					Quantity:  crossQty,
				})
			} else if availableQty > 0 {
				// Market sell — crosses the bid
				if crossQty > availableQty {
					crossQty = availableQty
				}
				actions = append(actions, AgentAction{
					ListingID: h.ListingID,
					Direction: "ask",
					OrderType: "market",
					Quantity:  crossQty,
				})
			}
		}

		actions = append(actions, AgentAction{
			ListingID: h.ListingID,
			Direction: "bid",
			OrderType: "limit",
			Price:     bidPrice,
			Quantity:  qty,
		})

		actions = append(actions, AgentAction{
			ListingID: h.ListingID,
			Direction: "ask",
			OrderType: "limit",
			Price:     askPrice,
			Quantity:  askQty,
		})
	}

	return actions
}

// stddev computes the population standard deviation of a slice of decimal values.
// Returns zero if there are fewer than two data points.
func stddev(prices []decimal.Decimal) decimal.Decimal {
	n := len(prices)
	if n < 2 {
		return decimal.Zero
	}

	// Calculate mean.
	sum := decimal.Zero
	for _, p := range prices {
		sum = sum.Add(p)
	}
	mean := sum.Div(decimal.NewFromInt(int64(n)))

	// Sum of squared deviations.
	sumSq := decimal.Zero
	for _, p := range prices {
		diff := p.Sub(mean)
		sumSq = sumSq.Add(diff.Mul(diff))
	}

	variance, _ := sumSq.Div(decimal.NewFromInt(int64(n))).Float64()
	return decimal.NewFromFloat(math.Sqrt(variance))
}
