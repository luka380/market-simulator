package simulation

import (
	"maps"
	"slices"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
)

// sortedIDs returns the keys of a map in ascending order. Agents iterate over it
// instead of the map so that a seeded random source gives repeatable decisions.
func sortedIDs[V any](m map[uint64]V) []uint64 {
	return slices.Sorted(maps.Keys(m))
}

// WealthBias returns a value between -1.0 and 1.0 indicating how wealthy the
// agent is relative to their archetype's expected cash range.
// Positive = more cash than average (should buy more / sell less)
// Negative = less cash than average (should sell more / buy less)
// Buying is what spends cash, so this lets cash return to the average.
func WealthBias(agent *model.SimAgent) float64 {
	// Midpoint cash by archetype
	midpoints := map[string]float64{
		"market_maker":   5_500_000,
		"day_trader":     550_000,
		"institutional":  27_500_000,
		"trend_follower": 2_750_000,
	}

	mid, ok := midpoints[agent.Archetype]
	if !ok || mid == 0 {
		return 0
	}

	cash := agent.CashBalance.InexactFloat64()
	// How far from midpoint as a ratio: >1 means richer, <1 means poorer
	ratio := cash / mid

	// Clamp to [-1, 1] range using tanh-like mapping
	// ratio=2 → bias≈0.5 (moderately wealthy, buy more)
	// ratio=0.5 → bias≈-0.5 (moderately poor, sell more)
	// ratio=1 → bias≈0 (normal)
	bias := (ratio - 1.0) / (ratio + 1.0)
	if bias > 1.0 {
		bias = 1.0
	}
	if bias < -1.0 {
		bias = -1.0
	}
	return bias
}

// AgentAction represents a single order action emitted by an agent for one tick.
type AgentAction struct {
	ListingID uint64
	Direction string          // "bid" or "ask"
	OrderType string          // "limit" or "market"
	Price     decimal.Decimal // meaningful only for limit orders
	Quantity  int64
}

// ListingSnapshot carries a point-in-time view of a single listing's market state,
// passed to each agent on every simulation tick.
type ListingSnapshot struct {
	ListingID  uint64
	BestBid    decimal.Decimal
	BestAsk    decimal.Decimal
	LastPrice  decimal.Decimal
	Volume     int64
	PriceTicks []decimal.Decimal // last N prices for trend analysis
}

// Agent is the interface every simulated-agent archetype must satisfy.
// Decide is called once per simulation tick and may return an empty slice (hold).
// fastMultiplier scales agent activity and order sizes (1.0 = normal speed).
type Agent interface {
	Decide(agent *model.SimAgent, holdings []model.SimAgentHolding, marketData map[uint64]ListingSnapshot, fastMultiplier float64) []AgentAction
}
