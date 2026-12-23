package seed

import (
	"log"
	"math"
	"math/rand"
	"time"

	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
)

// SeedHistory writes a synthetic price history over the given number of days
// before now, the market time, for listings that have none in that period. It
// returns how many listings that were.
func SeedHistory(influxClient *influx.Client, listings []model.Listing, days int, now time.Time) (int, error) {
	// The last points before a restart can be a little newer than the stored
	// market time.
	existing, err := influxClient.ListingsWithHistory(now.AddDate(0, 0, -days), now.AddDate(0, 0, 1))
	if err != nil {
		return 0, err
	}
	seeded := 0

	rng := rand.New(rand.NewSource(42)) // deterministic

	// Accumulate points across multiple listings and flush in large batches
	const flushSize = 50000
	var accumulated []influx.PricePoint

	for i, listing := range listings {
		if existing[listing.ID] || listing.Price.IsZero() {
			continue
		}
		seeded++
		livePrice, _ := listing.Price.Float64()

		// Different volatility by security type
		var sigma float64
		switch listing.SecurityType {
		case "forex":
			sigma = 0.001
		case "futures":
			sigma = 0.003
		default: // stock, option
			sigma = 0.005
		}

		points := generateRandomWalk(rng, listing.ID, livePrice, days, sigma, now)
		accumulated = append(accumulated, points...)

		// Flush when accumulated enough
		if len(accumulated) >= flushSize {
			if err := influxClient.WriteBatch(accumulated); err != nil {
				return seeded, err
			}
			accumulated = accumulated[:0]
		}

		if (i+1)%500 == 0 {
			log.Printf("history seeder: %d/%d listings done", i+1, len(listings))
		}
	}

	// Flush remaining
	if len(accumulated) > 0 {
		if err := influxClient.WriteBatch(accumulated); err != nil {
			return seeded, err
		}
	}

	return seeded, nil
}

// generateRandomWalk creates a price series, one point per 30 minutes, that ends
// at the live price at the given time, so that a chart continues without a jump.
func generateRandomWalk(rng *rand.Rand, listingID uint64, livePrice float64, days int, sigma float64, end time.Time) []influx.PricePoint {
	const interval = 30 * time.Minute
	points := make([]influx.PricePoint, days*48+1)

	// The walk is generated backwards from its known end. Multiplying keeps every
	// price positive.
	price := livePrice
	for i := len(points) - 1; i >= 0; i-- {
		points[i] = influx.PricePoint{
			ListingID: listingID,
			Price:     price,
			High:      price * (1 + math.Abs(rng.NormFloat64()*sigma*0.5)),
			Low:       price / (1 + math.Abs(rng.NormFloat64()*sigma*0.5)),
			Volume:    int64(100 + rng.Intn(900)), // 100-999
			Timestamp: end.Add(-time.Duration(len(points)-1-i) * interval),
		}
		price *= math.Exp(rng.NormFloat64() * sigma)
	}
	return points
}
