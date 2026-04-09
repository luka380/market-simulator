package simulation

import (
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

type DayTraderAgent struct{}

func (a *DayTraderAgent) Decide(agent *model.SimAgent, holdings []model.SimAgentHolding, marketData map[uint64]ListingSnapshot) []AgentAction {
	var actions []AgentAction

	// Build a holdings map for quick lookup
	holdingsMap := make(map[uint64]int64)
	for _, h := range holdings {
		holdingsMap[h.ListingID] = h.Quantity
	}

	// Count unique positions
	uniquePositions := len(holdingsMap)

	// If holding too many unique positions (>15), sell some randomly
	if uniquePositions > 15 {
		count := 0
		for lid, qty := range holdingsMap {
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

	for listingID, snap := range marketData {
		// Act on ~50% of listings
		if rand.Intn(2) == 0 {
			continue
		}

		// Skip with 50% probability
		if rand.Intn(2) == 0 {
			continue
		}

		ticks := snap.PriceTicks
		if len(ticks) < 5 {
			continue
		}

		// Calculate average of last 5-10 prices
		lookback := 5 + rand.Intn(6) // 5 to 10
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

		if lastPrice.GreaterThan(avg) {
			// Trending up: buy limit at LastPrice * 1.001
			buyPrice := lastPrice.Mul(decimal.NewFromFloat(1.001))
			// qty 1-20, scaled by risk_tolerance
			baseQty := int64(1 + rand.Intn(20))
			qty := int64(float64(baseQty) * riskScale)
			if qty < 1 {
				qty = 1
			}
			actions = append(actions, AgentAction{
				ListingID: listingID,
				Direction: "bid",
				OrderType: "limit",
				Price:     buyPrice,
				Quantity:  qty,
			})
		} else if lastPrice.LessThan(avg) {
			// Trending down: sell if holding
			held := holdingsMap[listingID]
			if held <= 0 {
				continue
			}
			sellPrice := lastPrice.Mul(decimal.NewFromFloat(0.999))
			sellQty := held
			if sellQty > 20 {
				sellQty = 20
			}
			actions = append(actions, AgentAction{
				ListingID: listingID,
				Direction: "ask",
				OrderType: "limit",
				Price:     sellPrice,
				Quantity:  sellQty,
			})
		}
	}

	return actions
}
