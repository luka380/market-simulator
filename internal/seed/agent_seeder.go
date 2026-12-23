package seed

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"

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
	share         float64 // of all agents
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
		share:         0.20,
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
		share:         0.30,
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
		share:         0.20,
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
		share:         0.30,
		cashMin:       500_000,
		cashMax:       5_000_000,
		riskMin:       0.4,
		riskMax:       0.7,
		holdingCount:  30,
		holdingMinQty: 20,
		holdingMaxQty: 100,
	},
}

// SeedAgents creates the agents that are missing to reach the given number, each
// with cash and a random set of holdings, and gives the market makers units of
// every listing that nobody holds. It returns how many agents were created.
func SeedAgents(db *gorm.DB, count int) (int, error) {
	created := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		created, err = seedAgents(tx, count)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("agent seeder: %w", err)
	}
	return created, nil
}

func seedAgents(tx *gorm.DB, count int) (int, error) {
	agentRepo := repository.NewAgentRepository(tx)
	existing, err := agentRepo.Count()
	if err != nil {
		return 0, err
	}
	missing := max(count-int(existing), 0)
	listings, err := repository.NewListingRepository(tx).ListAll()
	if err != nil {
		return 0, err
	}
	// A fixed seed gives the same market on every first start.
	rng := rand.New(rand.NewSource(42 + existing))

	holdings := newHoldings{index: make(map[holdingKey]int)}
	totals := repository.NewMarketTotalRepository(tx)
	for i, cfg := range archetypeConfigs {
		n := int(float64(missing) * cfg.share)
		if i == len(archetypeConfigs)-1 { // the last one absorbs what rounding lost
			n = missing
			for _, other := range archetypeConfigs[:i] {
				n -= int(float64(missing) * other.share)
			}
		}
		for range n {
			agent := newAgent(rng, &cfg)
			if err := agentRepo.Create(agent); err != nil {
				return 0, fmt.Errorf("create agent: %w", err)
			}
			if err := totals.AddCash(agent.CashBalance); err != nil {
				return 0, err
			}
			for _, idx := range rng.Perm(len(listings))[:min(cfg.holdingCount, len(listings))] {
				listing := listings[idx]
				qty := cfg.holdingMinQty + rng.Int63n(cfg.holdingMaxQty-cfg.holdingMinQty+1)
				holdings.add(agent.ID, listing.ID, qty, listing.Price)
			}
		}
	}

	var makers []uint64
	if err := tx.Model(&model.SimAgent{}).Where("archetype = 'market_maker'").Order("id").Pluck("id", &makers).Error; err != nil {
		return 0, err
	}
	var held []uint64
	if err := tx.Model(&model.SimAgentHolding{}).Distinct().Pluck("listing_id", &held).Error; err != nil {
		return 0, err
	}
	hasHolder := make(map[uint64]bool, len(held))
	for _, id := range held {
		hasHolder[id] = true
	}
	listings = slices.DeleteFunc(listings, func(l model.Listing) bool { return hasHolder[l.ID] })
	seedMarket(rng, listings, makers, &holdings)

	if len(holdings.rows) == 0 {
		return missing, nil
	}
	if err := tx.CreateInBatches(holdings.rows, 500).Error; err != nil {
		return 0, fmt.Errorf("create holdings: %w", err)
	}
	units := make(map[uint64]int64)
	for _, h := range holdings.rows {
		units[h.ListingID] += h.Quantity
	}
	for _, id := range slices.Sorted(maps.Keys(units)) {
		if err := totals.AddUnits(id, units[id]); err != nil {
			return 0, err
		}
	}
	return missing, nil
}

func newAgent(rng *rand.Rand, cfg *archetypeConfig) *model.SimAgent {
	between := func(low, high float64) decimal.Decimal {
		return decimal.NewFromFloat(low + rng.Float64()*(high-low)).Round(4)
	}
	return &model.SimAgent{
		Name:          firstNames[rng.Intn(len(firstNames))] + " " + lastNames[rng.Intn(len(lastNames))],
		Archetype:     cfg.name,
		CashBalance:   between(cfg.cashMin, cfg.cashMax),
		RiskTolerance: between(cfg.riskMin, cfg.riskMax),
	}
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
