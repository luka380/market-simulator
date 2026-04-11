package seed

import (
	"fmt"
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var firstNames = []string{
	"James", "Mary", "John", "Patricia", "Robert", "Jennifer", "Michael", "Linda",
	"William", "Barbara", "David", "Elizabeth", "Richard", "Susan", "Joseph", "Jessica",
	"Thomas", "Sarah", "Charles", "Karen", "Christopher", "Lisa", "Daniel", "Nancy",
	"Matthew", "Betty", "Anthony", "Margaret", "Mark", "Sandra",
}

var lastNames = []string{
	"Smith", "Johnson", "Williams", "Brown", "Jones", "Garcia", "Miller", "Davis",
	"Rodriguez", "Martinez", "Hernandez", "Lopez", "Gonzalez", "Wilson", "Anderson",
	"Thomas", "Taylor", "Moore", "Jackson", "Martin", "Lee", "Perez", "Thompson",
	"White", "Harris", "Sanchez", "Clark", "Ramirez", "Lewis", "Robinson",
}

type archetypeConfig struct {
	name          string
	cashMin       float64
	cashMax       float64
	riskMin       float64
	riskMax       float64
	holdingCount  int // number of listings to hold
	holdingMinQty int64
	holdingMaxQty int64
}

var archetypeConfigs = []archetypeConfig{
	{
		name:          "market_maker",
		cashMin:       1_000_000,
		cashMax:       10_000_000,
		riskMin:       0.3,
		riskMax:       0.5,
		holdingCount:  50,
		holdingMinQty: 20,
		holdingMaxQty: 50,
	},
	{
		name:          "day_trader",
		cashMin:       100_000,
		cashMax:       1_000_000,
		riskMin:       0.6,
		riskMax:       0.9,
		holdingCount:  10,
		holdingMinQty: 5,
		holdingMaxQty: 20,
	},
	{
		name:          "institutional",
		cashMin:       5_000_000,
		cashMax:       50_000_000,
		riskMin:       0.2,
		riskMax:       0.4,
		holdingCount:  20,
		holdingMinQty: 100,
		holdingMaxQty: 500,
	},
	{
		name:          "trend_follower",
		cashMin:       500_000,
		cashMax:       5_000_000,
		riskMin:       0.4,
		riskMax:       0.7,
		holdingCount:  30,
		holdingMinQty: 20,
		holdingMaxQty: 100,
	},
}

// agentDistribution defines how many of each archetype to create out of the total count.
// Proportions: market_maker=20%, day_trader=30%, institutional=20%, trend_follower=30%.
type archetypeProportion struct {
	archetype  string
	proportion float64
}

var archetypeProportions = []archetypeProportion{
	{"market_maker", 0.20},
	{"day_trader", 0.30},
	{"institutional", 0.20},
	{"trend_follower", 0.30},
}

// SeedAgents generates sim agents with initial holdings.
// It checks existing agent count first and skips seeding if agents already exist.
// Returns the number of agents seeded and any error.
func SeedAgents(db *gorm.DB, count int) (int, error) {
	agentRepo := repository.NewAgentRepository(db)
	listingRepo := repository.NewListingRepository(db)

	existing, err := agentRepo.Count()
	if err != nil {
		return 0, fmt.Errorf("agent seeder: count agents: %w", err)
	}
	if existing >= int64(count) {
		return 0, nil // already have enough agents
	}

	listings, err := listingRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("agent seeder: list listings: %w", err)
	}

	// Deterministic RNG with fixed seed for idempotent runs.
	//nolint:gosec
	rng := rand.New(rand.NewSource(42))

	// Build archetype config map for quick lookup.
	cfgByName := make(map[string]archetypeConfig, len(archetypeConfigs))
	for _, c := range archetypeConfigs {
		cfgByName[c.name] = c
	}

	// Determine counts per archetype (last archetype absorbs remainder).
	type archetypeCount struct {
		name  string
		count int
	}
	var distribution []archetypeCount
	remaining := count
	for i, ap := range archetypeProportions {
		var n int
		if i == len(archetypeProportions)-1 {
			n = remaining
		} else {
			n = int(float64(count) * ap.proportion)
		}
		distribution = append(distribution, archetypeCount{name: ap.archetype, count: n})
		remaining -= n
	}

	seeded := 0
	for _, d := range distribution {
		cfg := cfgByName[d.name]
		for i := 0; i < d.count; i++ {
			firstName := firstNames[rng.Intn(len(firstNames))]
			lastName := lastNames[rng.Intn(len(lastNames))]
			name := fmt.Sprintf("%s %s", firstName, lastName)

			cashRange := cfg.cashMax - cfg.cashMin
			cash := cfg.cashMin + rng.Float64()*cashRange
			cashDec := decimal.NewFromFloat(cash).Round(4)

			riskRange := cfg.riskMax - cfg.riskMin
			risk := cfg.riskMin + rng.Float64()*riskRange
			riskDec := decimal.NewFromFloat(risk).Round(4)

			agent := &model.SimAgent{
				Name:          name,
				Archetype:     cfg.name,
				CashBalance:   cashDec,
				RiskTolerance: riskDec,
			}

			if err := agentRepo.Create(agent); err != nil {
				return seeded, fmt.Errorf("agent seeder: create agent %q: %w", name, err)
			}

			// Assign initial holdings from a random subset of listings.
			if len(listings) > 0 && cfg.holdingCount > 0 {
				holdingCount := cfg.holdingCount
				if holdingCount > len(listings) {
					holdingCount = len(listings)
				}

				// Shuffle a copy of listing indices to pick a random subset.
				indices := make([]int, len(listings))
				for j := range indices {
					indices[j] = j
				}
				rng.Shuffle(len(indices), func(a, b int) {
					indices[a], indices[b] = indices[b], indices[a]
				})
				selected := indices[:holdingCount]

				for _, idx := range selected {
					listing := listings[idx]
					qtyRange := cfg.holdingMaxQty - cfg.holdingMinQty + 1
					qty := cfg.holdingMinQty + rng.Int63n(qtyRange)

					avgPrice := listing.Price
					if avgPrice.IsZero() {
						avgPrice = decimal.NewFromFloat(1.0)
					}

					holding := &model.SimAgentHolding{
						AgentID:     agent.ID,
						ListingID:   listing.ID,
						Quantity:    qty,
						AvgBuyPrice: avgPrice,
					}

					if err := agentRepo.UpsertHolding(holding); err != nil {
						return seeded, fmt.Errorf("agent seeder: upsert holding for agent %d listing %d: %w", agent.ID, listing.ID, err)
					}
				}
			}

			seeded++
		}
	}

	return seeded, nil
}
