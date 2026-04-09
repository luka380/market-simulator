package simulation

import (
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

type InstitutionalAgent struct {
	lastActTick map[uint64]int
	tickCount   int
}

func NewInstitutionalAgent() *InstitutionalAgent {
	return &InstitutionalAgent{lastActTick: make(map[uint64]int)}
}

func (a *InstitutionalAgent) Decide(agent *model.SimAgent, holdings []model.SimAgentHolding, marketData map[uint64]ListingSnapshot) []AgentAction {
	a.tickCount++
	var actions []AgentAction

	// Only act every 5-15 ticks
	interval := 5 + rand.Intn(11) // 5 to 15
	if a.tickCount%interval != 0 {
		return actions
	}

	riskScale := agent.RiskTolerance.InexactFloat64()
	if riskScale <= 0 {
		riskScale = 0.5
	}

	// Collect listing IDs for random selection
	listingIDs := make([]uint64, 0, len(marketData))
	for lid := range marketData {
		listingIDs = append(listingIDs, lid)
	}
	if len(listingIDs) == 0 {
		return actions
	}

	// Pick 1-3 random listings
	numListings := 1 + rand.Intn(3)
	if numListings > len(listingIDs) {
		numListings = len(listingIDs)
	}
	// Shuffle and take first numListings
	rand.Shuffle(len(listingIDs), func(i, j int) {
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
				if rand.Intn(2) == 0 {
					direction = "bid"
				} else {
					direction = "ask"
				}
			}
		} else {
			// Not enough data → random
			if rand.Intn(2) == 0 {
				direction = "bid"
			} else {
				direction = "ask"
			}
		}

		// Large orders: 50-500 units, scaled by risk_tolerance
		baseQty := int64(50 + rand.Intn(451)) // 50 to 500
		qty := int64(float64(baseQty) * riskScale)
		if qty < 1 {
			qty = 1
		}

		// Price 0.3-1.0% off market
		spreadPct := 0.003 + rand.Float64()*0.007 // 0.003 to 0.010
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
			budget := agent.CashBalance.Mul(decimal.NewFromFloat(0.1))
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
