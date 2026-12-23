package simulation

import (
	"math/rand"

	"github.com/shopspring/decimal"
)

type TrendFollowerAgent struct {
	rng *rand.Rand
}

// NewTrendFollowerAgent creates the archetype with its own random source.
func NewTrendFollowerAgent(rng *rand.Rand) *TrendFollowerAgent {
	return &TrendFollowerAgent{rng: rng}
}

// trendFollowerInterest: trend followers trade everything, but there are so many
// options that they would do nothing else.
var trendFollowerInterest = interest{"stock": 1, "forex": 1, "futures": 1, "option": 0.15}

func (a *TrendFollowerAgent) Decide(view View) []AgentAction {
	var actions []AgentAction
	agent, marketData, fastMultiplier := view.Agent, view.Market, view.Speed
	holdingsMap := view.available()

	riskScale := agent.RiskTolerance.InexactFloat64()
	if riskScale <= 0 {
		riskScale = 0.5
	}

	for _, listingID := range sortedIDs(marketData) {
		snap := marketData[listingID]
		// Act on ~30% of listings, scaled by fast multiplier up to 90%
		if a.rng.Float64() >= min(0.3*fastMultiplier, 0.9)*trendFollowerInterest.in(&snap) {
			continue
		}

		ticks := snap.PriceTicks
		// Need at least 30 PriceTicks for analysis
		if len(ticks) < 30 {
			continue
		}

		// Short MA: last 10 ticks
		shortTicks := ticks[len(ticks)-10:]
		shortSum := decimal.Zero
		for _, p := range shortTicks {
			shortSum = shortSum.Add(p)
		}
		shortMA := shortSum.Div(decimal.NewFromInt(10))

		// Long MA: last 30 ticks
		longTicks := ticks[len(ticks)-30:]
		longSum := decimal.Zero
		for _, p := range longTicks {
			longSum = longSum.Add(p)
		}
		longMA := longSum.Div(decimal.NewFromInt(30))

		if longMA.IsZero() || snap.LastPrice.IsZero() {
			continue
		}

		buyThreshold := longMA.Mul(decimal.NewFromFloat(1.0 + 0.001/fastMultiplier))
		sellThreshold := longMA.Mul(decimal.NewFromFloat(1.0 - 0.001/fastMultiplier))

		// Wealth bias: agents with much cash buy more and sell less
		bias := WealthBias(agent)
		buyScale, sellScale := 1.0+bias*0.5, 1.0-bias*0.5

		if shortMA.GreaterThan(buyThreshold) {
			// Buy signal
			buyPrice := snap.LastPrice.Mul(decimal.NewFromFloat(1.0005))
			baseQty := int64(10 + a.rng.Intn(91)) // 10 to 100
			qty := int64(float64(baseQty) * riskScale * fastMultiplier * buyScale)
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
		} else if shortMA.LessThan(sellThreshold) {
			// Sell signal — only if holding
			held := holdingsMap[listingID]
			if held <= 0 {
				continue
			}
			sellPrice := snap.LastPrice.Mul(decimal.NewFromFloat(0.9995))
			qty := held
			maxQty := int64(float64(100) * fastMultiplier * sellScale)
			if maxQty < 1 {
				maxQty = 1
			}
			if qty > maxQty {
				qty = maxQty
			}
			actions = append(actions, AgentAction{
				ListingID: listingID,
				Direction: "ask",
				OrderType: "limit",
				Price:     sellPrice,
				Quantity:  qty,
			})
		}
	}

	return actions
}
