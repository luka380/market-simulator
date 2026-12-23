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

	holdings := newHoldings{index: make(map[holdingKey]int)}
	var makers []uint64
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

					holdings.add(agent.ID, listing.ID, qty, avgPrice)
				}
			}
			if cfg.name == "market_maker" {
				makers = append(makers, agent.ID)
			}

			seeded++
		}
	}

	seedMarket(rng, listings, makers, &holdings)
	if err := db.CreateInBatches(holdings.rows, 500).Error; err != nil {
		return seeded, fmt.Errorf("agent seeder: create holdings: %w", err)
	}
	return seeded, nil
}

// newHoldings collects holdings with at most one row per agent and listing.
type newHoldings struct {
	rows  []model.SimAgentHolding
	index map[holdingKey]int
}

func (h *newHoldings) add(agentID, listingID uint64, qty int64, price decimal.Decimal) {
	key := holdingKey{agentID, listingID}
	if i, ok := h.index[key]; ok {
		h.rows[i].Quantity += qty
		return
	}
	h.index[key] = len(h.rows)
	h.rows = append(h.rows, model.SimAgentHolding{AgentID: agentID, ListingID: listingID, Quantity: qty, AvgBuyPrice: price})
}

// makersPerListing is how many market makers share the units of a listing.
const makersPerListing = 2

// seedMarket gives the market makers units of every stock, future and currency
// pair. Nobody can sell what nobody holds, and there are far more listings than
// the random holdings of the agents cover. A stock has 1000 to 5000 units, 60 %
// of them on its first exchange and the rest spread over the others.
func seedMarket(rng *rand.Rand, listings []model.Listing, makers []uint64, holdings *newHoldings) {
	if len(makers) == 0 {
		return
	}
	stocks := make(map[uint64][]model.Listing)
	var order []uint64
	share := func(l model.Listing, units int64) {
		n := min(makersPerListing, len(makers))
		for i, m := range rng.Perm(len(makers))[:n] {
			part := units / int64(n)
			if i == 0 {
				part += units % int64(n)
			}
			holdings.add(makers[m], l.ID, part, l.Price)
		}
	}
	for _, l := range listings {
		switch l.SecurityType {
		case "stock":
			if stocks[l.SecurityID] == nil {
				order = append(order, l.SecurityID)
			}
			stocks[l.SecurityID] = append(stocks[l.SecurityID], l)
		case "futures":
			share(l, 500+rng.Int63n(1501))
		case "forex":
			share(l, 100_000+rng.Int63n(100_001))
		}
	}
	for _, id := range order {
		units := 1000 + rng.Int63n(4001)
		home, others := stocks[id][0], stocks[id][1:]
		if len(others) == 0 {
			share(home, units)
			continue
		}
		share(home, units*6/10)
		for _, l := range others {
			share(l, units*4/10/int64(len(others)))
		}
	}
}
