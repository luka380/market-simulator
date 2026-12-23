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

// AgentAction is one thing an agent does in a tick: it places an order or, if
// Cancel is set, takes back one of its own.
type AgentAction struct {
	ListingID uint64
	Direction string          // "bid" or "ask"
	OrderType string          // "limit" or "market"
	Price     decimal.Decimal // meaningful only for limit orders
	Quantity  int64
	Cancel    uint64 // ID of the order to cancel
}

// ListingSnapshot is the state of one listing at the start of a tick.
type ListingSnapshot struct {
	ListingID    uint64
	SecurityType string
	Liquidity    string // of a currency pair: "high", "medium" or "low"
	BestBid      decimal.Decimal
	BestAsk      decimal.Decimal
	LastPrice    decimal.Decimal
	FairValue    decimal.Decimal // what the security is worth, zero if unknown
	Volume       int64
	PriceTicks   []decimal.Decimal // last N prices for trend analysis
	Closing      bool              // the trading day ends soon
}

// View is what an agent sees when it decides.
type View struct {
	Agent    *model.SimAgent
	Holdings []model.SimAgentHolding
	Orders   []model.OrderBookEntry // its own resting orders
	Market   map[uint64]ListingSnapshot
	// Speed scales activity and order sizes, 1 is normal.
	Speed float64
	// Repost asks a market maker only to renew quotes that were taken.
	Repost bool
}

// available returns the units of each listing that the agent can still offer.
func (v *View) available() map[uint64]int64 {
	units := make(map[uint64]int64, len(v.Holdings))
	for _, h := range v.Holdings {
		units[h.ListingID] = h.AvailableQuantity()
	}
	return units
}

// Agent is one archetype. Decide is called when an agent is selected in a tick
// and may return nothing.
type Agent interface {
	Decide(view View) []AgentAction
}

// interest is how much an archetype cares for each type of security, from 0 to 1.
type interest map[string]float64

// in returns the interest in a listing. Currency pairs that few people trade get
// less of it. An unknown type gets full interest.
func (i interest) in(l *ListingSnapshot) float64 {
	factor, ok := i[l.SecurityType]
	if !ok {
		factor = 1
	}
	switch l.Liquidity {
	case "medium":
		factor *= 0.6
	case "low":
		factor *= 0.3
	}
	return factor
}
