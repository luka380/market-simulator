package seed

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// SeedOrderBooks seeds initial order book depth by having agents place resting
// limit orders directly into the DB. It must be called AFTER agents and listings
// are seeded.
//
// The engine parameter is accepted for API compatibility / future use but is NOT
// called during seeding — we insert OrderBookEntry records directly so that orders
// rest on the book rather than immediately matching.
//
// Uses a deterministic RNG (seed 99) for reproducible results.
func SeedOrderBooks(db *gorm.DB, _ *orderbook.Engine) error {
	// Skip if order book entries already exist.
	var count int64
	if err := db.Model(&model.OrderBookEntry{}).Count(&count).Error; err != nil {
		return fmt.Errorf("orderbook seeder: count entries: %w", err)
	}
	if count > 0 {
		return nil
	}

	// Load all agents and listings.
	var agents []model.SimAgent
	if err := db.Find(&agents).Error; err != nil {
		return fmt.Errorf("orderbook seeder: load agents: %w", err)
	}
	if len(agents) == 0 {
		return fmt.Errorf("orderbook seeder: no agents found; seed agents first")
	}

	var listings []model.Listing
	if err := db.Find(&listings).Error; err != nil {
		return fmt.Errorf("orderbook seeder: load listings: %w", err)
	}
	if len(listings) == 0 {
		return fmt.Errorf("orderbook seeder: no listings found; seed listings first")
	}

	// Group agents by archetype.
	byArchetype := make(map[string][]model.SimAgent)
	for _, a := range agents {
		byArchetype[a.Archetype] = append(byArchetype[a.Archetype], a)
	}

	// Deterministic RNG for reproducible seeding.
	//nolint:gosec
	rng := rand.New(rand.NewSource(99))

	now := time.Now().UTC()
	var entries []model.OrderBookEntry

	// --- Market makers: post both a bid and an ask for ~50 random listings each ---
	for _, agent := range byArchetype["market_maker"] {
		agentID := agent.ID
		// Pick ~50 random listings (or all if fewer exist).
		n := 50
		if n > len(listings) {
			n = len(listings)
		}
		indices := rng.Perm(len(listings))[:n]

		for _, idx := range indices {
			listing := listings[idx]
			if listing.Price.IsZero() {
				continue
			}

			// Spread between 0.001 and 0.005.
			spread := 0.001 + rng.Float64()*0.004
			spreadDec := decimal.NewFromFloat(spread)

			askPrice := listing.Price.Mul(decimal.NewFromFloat(1).Add(spreadDec))
			bidPrice := listing.Price.Mul(decimal.NewFromFloat(1).Sub(spreadDec))

			// Quantity: 10-50 units.
			qty := int64(10 + rng.Intn(41))

			aid := agentID
			entries = append(entries,
				model.OrderBookEntry{
					ListingID:         listing.ID,
					Direction:         "ask",
					OrderType:         "limit",
					Price:             &askPrice,
					Quantity:          qty,
					RemainingQuantity: qty,
					AgentID:           &aid,
					Status:            "active",
					Version:           1,
					CreatedAt:         now,
				},
				model.OrderBookEntry{
					ListingID:         listing.ID,
					Direction:         "bid",
					OrderType:         "limit",
					Price:             &bidPrice,
					Quantity:          qty,
					RemainingQuantity: qty,
					AgentID:           &aid,
					Status:            "active",
					Version:           1,
					CreatedAt:         now,
				},
			)
		}
	}

	// --- Day traders: ~10 listings, 30% bid chance, 20% ask chance, qty 5-20 ---
	entries = append(entries, seedNonMakerAgents(rng, byArchetype["day_trader"], listings, 10, 5, 15, now)...)

	// --- Institutional: ~20 listings, 30% bid chance, 20% ask chance, qty 50-200 ---
	entries = append(entries, seedNonMakerAgents(rng, byArchetype["institutional"], listings, 20, 50, 150, now)...)

	// --- Trend followers: ~30 listings, 30% bid chance, 20% ask chance, qty 10-50 ---
	entries = append(entries, seedNonMakerAgents(rng, byArchetype["trend_follower"], listings, 30, 10, 40, now)...)

	if len(entries) == 0 {
		return nil
	}

	// Batch insert directly — no matching, orders simply rest on the book.
	if err := db.CreateInBatches(entries, 500).Error; err != nil {
		return fmt.Errorf("orderbook seeder: batch insert: %w", err)
	}

	return nil
}

// seedNonMakerAgents generates resting limit orders for non-market-maker agents.
// Each agent picks up to maxListings random listings. For each:
//   - 30% chance of posting a bid 0.5-2% below market price
//   - 20% chance of posting an ask 0.5-2% above market price
//
// Quantity is uniformly random in [minQty, minQty+qtyRange].
func seedNonMakerAgents(
	rng *rand.Rand,
	agents []model.SimAgent,
	listings []model.Listing,
	maxListings int,
	minQty int,
	qtyRange int,
	now time.Time,
) []model.OrderBookEntry {
	if len(agents) == 0 || len(listings) == 0 {
		return nil
	}

	n := maxListings
	if n > len(listings) {
		n = len(listings)
	}

	var entries []model.OrderBookEntry
	for _, agent := range agents {
		agentID := agent.ID
		indices := rng.Perm(len(listings))[:n]

		for _, idx := range indices {
			listing := listings[idx]
			if listing.Price.IsZero() {
				continue
			}

			qty := int64(minQty + rng.Intn(qtyRange+1))

			// 30% chance of bid at 0.5-2% below market.
			if rng.Float64() < 0.30 {
				offset := 0.005 + rng.Float64()*0.015
				bidPrice := listing.Price.Mul(decimal.NewFromFloat(1 - offset))
				aid := agentID
				entries = append(entries, model.OrderBookEntry{
					ListingID:         listing.ID,
					Direction:         "bid",
					OrderType:         "limit",
					Price:             &bidPrice,
					Quantity:          qty,
					RemainingQuantity: qty,
					AgentID:           &aid,
					Status:            "active",
					Version:           1,
					CreatedAt:         now,
				})
			}

			// 20% chance of ask at 0.5-2% above market.
			if rng.Float64() < 0.20 {
				offset := 0.005 + rng.Float64()*0.015
				askPrice := listing.Price.Mul(decimal.NewFromFloat(1 + offset))
				aid := agentID
				entries = append(entries, model.OrderBookEntry{
					ListingID:         listing.ID,
					Direction:         "ask",
					OrderType:         "limit",
					Price:             &askPrice,
					Quantity:          qty,
					RemainingQuantity: qty,
					AgentID:           &aid,
					Status:            "active",
					Version:           1,
					CreatedAt:         now,
				})
			}
		}
	}

	return entries
}
