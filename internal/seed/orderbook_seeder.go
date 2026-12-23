package seed

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type cashLockEntry struct {
	agentID uint64
	amount  decimal.Decimal
}

type holdingLockEntry struct {
	agentID   uint64
	listingID uint64
	qty       int64
}

// SeedOrderBooks seeds initial order book depth by having agents place resting
// limit orders directly into the DB. It must be called AFTER agents and listings
// are seeded.
//
// Prices are rounded to what the database stores, or releasing the cash locked
// behind an order would leave a tiny rest.
//
// Entries are inserted directly, not through the engine, so that they rest on the
// book rather than immediately matching.
//
// Uses a deterministic RNG (seed 99) for reproducible results.
func SeedOrderBooks(db *gorm.DB) error {
	// Load all agents and listings.
	var agents []model.SimAgent
	if err := db.Order("id").Find(&agents).Error; err != nil {
		return fmt.Errorf("orderbook seeder: load agents: %w", err)
	}
	if len(agents) == 0 {
		return fmt.Errorf("orderbook seeder: no agents found; seed agents first")
	}

	// Listings that ever had an order are left to the agents.
	var listings []model.Listing
	if err := db.Where("expired_at IS NULL AND id NOT IN (?)", db.Model(&model.OrderBookEntry{}).Select("listing_id")).
		Order("id").Find(&listings).Error; err != nil {
		return fmt.Errorf("orderbook seeder: load listings: %w", err)
	}
	if len(listings) == 0 {
		return nil
	}

	// Load all holdings into a map for tracking available quantities.
	var allHoldings []model.SimAgentHolding
	if err := db.Order("id").Find(&allHoldings).Error; err != nil {
		return fmt.Errorf("orderbook seeder: load holdings: %w", err)
	}
	// holdingAvail tracks remaining available quantity per agent+listing
	holdingAvail := make(map[holdingKey]int64)
	held := make(map[uint64][]model.Listing) // by agent
	byID := make(map[uint64]model.Listing, len(listings))
	for _, l := range listings {
		byID[l.ID] = l
	}
	for _, h := range allHoldings {
		if l, ok := byID[h.ListingID]; ok {
			held[h.AgentID] = append(held[h.AgentID], l)
		}
		holdingAvail[holdingKey{h.AgentID, h.ListingID}] = h.AvailableQuantity()
	}

	// Track available cash per agent.
	availCash := make(map[uint64]decimal.Decimal)
	for _, a := range agents {
		availCash[a.ID] = a.AvailableCash()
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
	var cashLocks []cashLockEntry
	var holdingLocks []holdingLockEntry

	// --- Market makers: post both a bid and an ask for ~50 of the listings they hold ---
	for _, agent := range byArchetype["market_maker"] {
		agentID := agent.ID
		own := held[agentID]
		for _, idx := range rng.Perm(len(own))[:min(50, len(own))] {
			listing := own[idx]
			if listing.Price.IsZero() {
				continue
			}

			// Spread between 0.001 and 0.005.
			spread := 0.001 + rng.Float64()*0.004
			spreadDec := decimal.NewFromFloat(spread)

			askPrice := listing.Price.Mul(decimal.NewFromFloat(1).Add(spreadDec)).Round(8)
			bidPrice := listing.Price.Mul(decimal.NewFromFloat(1).Sub(spreadDec)).Round(8)

			// Quantity: 10-50 units.
			qty := int64(10 + rng.Intn(41))

			// Check and deduct available cash for bid
			bidCost := bidPrice.Mul(decimal.NewFromInt(qty))
			if availCash[agentID].LessThan(bidCost) {
				continue
			}

			// Check and deduct available holdings for ask
			hk := holdingKey{agentID, listing.ID}
			if holdingAvail[hk] < qty {
				continue
			}

			availCash[agentID] = availCash[agentID].Sub(bidCost)
			holdingAvail[hk] -= qty

			cashLocks = append(cashLocks, cashLockEntry{agentID: agentID, amount: bidCost})
			holdingLocks = append(holdingLocks, holdingLockEntry{agentID: agentID, listingID: listing.ID, qty: qty})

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
	nonMakerEntries, nonMakerCL, nonMakerHL := seedNonMakerAgentsWithLocks(rng, byArchetype["day_trader"], listings, 10, 5, 15, now, availCash, holdingAvail)
	entries = append(entries, nonMakerEntries...)
	cashLocks = append(cashLocks, nonMakerCL...)
	holdingLocks = append(holdingLocks, nonMakerHL...)

	// --- Institutional: ~20 listings, 30% bid chance, 20% ask chance, qty 50-200 ---
	nonMakerEntries, nonMakerCL, nonMakerHL = seedNonMakerAgentsWithLocks(rng, byArchetype["institutional"], listings, 20, 50, 150, now, availCash, holdingAvail)
	entries = append(entries, nonMakerEntries...)
	cashLocks = append(cashLocks, nonMakerCL...)
	holdingLocks = append(holdingLocks, nonMakerHL...)

	// --- Trend followers: ~30 listings, 30% bid chance, 20% ask chance, qty 10-50 ---
	nonMakerEntries, nonMakerCL, nonMakerHL = seedNonMakerAgentsWithLocks(rng, byArchetype["trend_follower"], listings, 30, 10, 40, now, availCash, holdingAvail)
	entries = append(entries, nonMakerEntries...)
	cashLocks = append(cashLocks, nonMakerCL...)
	holdingLocks = append(holdingLocks, nonMakerHL...)

	if len(entries) == 0 {
		return nil
	}

	return db.Transaction(func(tx *gorm.DB) error {
		// Inserted directly, without matching: the orders simply rest on the book.
		if err := tx.CreateInBatches(entries, 500).Error; err != nil {
			return fmt.Errorf("orderbook seeder: batch insert: %w", err)
		}
		agentRepo := repository.NewAgentRepository(tx)
		cashByAgent := make(map[uint64]decimal.Decimal)
		for _, cl := range cashLocks {
			cashByAgent[cl.agentID] = cashByAgent[cl.agentID].Add(cl.amount)
		}
		for agentID, amount := range cashByAgent {
			if err := agentRepo.LockCash(tx, agentID, amount); err != nil {
				return fmt.Errorf("orderbook seeder: lock cash: %w", err)
			}
		}
		for _, hl := range holdingLocks {
			if err := agentRepo.LockHolding(tx, hl.agentID, hl.listingID, hl.qty); err != nil {
				return fmt.Errorf("orderbook seeder: lock holdings: %w", err)
			}
		}
		return nil
	})
}

type holdingKey struct {
	agentID   uint64
	listingID uint64
}

// seedNonMakerAgentsWithLocks generates resting limit orders for non-market-maker agents
// while tracking cash and holding availability.
// Each agent picks up to maxListings random listings. For each:
//   - 30% chance of posting a bid 0.5-2% below market price
//   - 20% chance of posting an ask 0.5-2% above market price
//
// Quantity is uniformly random in [minQty, minQty+qtyRange].
func seedNonMakerAgentsWithLocks(
	rng *rand.Rand,
	agents []model.SimAgent,
	listings []model.Listing,
	maxListings int,
	minQty int,
	qtyRange int,
	now time.Time,
	availCash map[uint64]decimal.Decimal,
	holdingAvail map[holdingKey]int64,
) ([]model.OrderBookEntry, []cashLockEntry, []holdingLockEntry) {
	if len(agents) == 0 || len(listings) == 0 {
		return nil, nil, nil
	}

	n := maxListings
	if n > len(listings) {
		n = len(listings)
	}

	var entries []model.OrderBookEntry
	var cashLocks []cashLockEntry
	var holdingLocks []holdingLockEntry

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
				bidPrice := listing.Price.Mul(decimal.NewFromFloat(1 - offset)).Round(8)
				bidCost := bidPrice.Mul(decimal.NewFromInt(qty))
				if availCash[agentID].GreaterThanOrEqual(bidCost) {
					availCash[agentID] = availCash[agentID].Sub(bidCost)
					cashLocks = append(cashLocks, cashLockEntry{agentID: agentID, amount: bidCost})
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
			}

			// 20% chance of ask at 0.5-2% above market.
			if rng.Float64() < 0.20 {
				offset := 0.005 + rng.Float64()*0.015
				askPrice := listing.Price.Mul(decimal.NewFromFloat(1 + offset)).Round(8)
				hk := holdingKey{agentID, listing.ID}
				if holdingAvail[hk] >= qty {
					holdingAvail[hk] -= qty
					holdingLocks = append(holdingLocks, holdingLockEntry{agentID: agentID, listingID: listing.ID, qty: qty})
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
	}

	return entries, cashLocks, holdingLocks
}
