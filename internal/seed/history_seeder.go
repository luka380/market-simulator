package seed

import (
	"log"
	"math"
	"math/rand"
	"time"

	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
)

// SeedHistory generates synthetic price history for all listings and writes to InfluxDB.
// Generates data at 30-minute intervals for the given number of days.
// Safe to call multiple times — existing data is simply overwritten (InfluxDB is append-only by timestamp).
func SeedHistory(influxClient *influx.Client, listings []model.Listing, days int) error {
	if influxClient == nil {
		log.Println("skipping history seeding: no InfluxDB client")
		return nil
	}

	rng := rand.New(rand.NewSource(42)) // deterministic

	// Accumulate points across multiple listings and flush in large batches
	const flushSize = 50000
	var accumulated []influx.PricePoint

	for i, listing := range listings {
		if listing.Price.IsZero() {
			continue
		}
		seedPrice, _ := listing.Price.Float64()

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

		points := generateRandomWalk(rng, listing.ID, seedPrice, days, sigma)
		accumulated = append(accumulated, points...)

		// Flush when accumulated enough
		if len(accumulated) >= flushSize {
			if err := influxClient.WriteBatch(accumulated); err != nil {
				return err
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
			return err
		}
	}

	log.Printf("history seeder: completed %d listings, %d days", len(listings), days)
	return nil
}

// generateRandomWalk creates a random walk price series.
// intervals = days * 24 * 2 (every 30 min)
func generateRandomWalk(rng *rand.Rand, listingID uint64, seedPrice float64, days int, sigma float64) []influx.PricePoint {
	intervals := days * 24 * 2 // 30-min intervals
	points := make([]influx.PricePoint, 0, intervals)

	price := seedPrice
	now := time.Now().UTC()
	startTime := now.Add(-time.Duration(days) * 24 * time.Hour)

	for i := 0; i < intervals; i++ {
		ts := startTime.Add(time.Duration(i) * 30 * time.Minute)

		// Mean reversion drift
		drift := -0.00001 * (price - seedPrice) / seedPrice
		noise := rng.NormFloat64() * sigma
		price = price * (1 + drift + noise)
		if price < 0.01 {
			price = 0.01
		} // floor

		high := price * (1 + math.Abs(rng.NormFloat64()*sigma*0.5))
		low := price * (1 - math.Abs(rng.NormFloat64()*sigma*0.5))
		if low < 0.01 {
			low = 0.01
		}

		// Volume: random in reasonable range
		volume := int64(100 + rng.Intn(900)) // 100-999

		points = append(points, influx.PricePoint{
			ListingID: listingID,
			Price:     price,
			High:      high,
			Low:       low,
			Volume:    volume,
			Timestamp: ts,
		})
	}

	return points
}
