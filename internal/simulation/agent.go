package simulation

import (
	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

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
