package main

import (
	"log"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/config"
	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/seed"
)

// seedMarket creates what the database does not have yet, in the order in which
// the parts depend on each other. A part that fails is reported and left out.
func seedMarket(db *gorm.DB, history *influx.Client, cfg *config.Config, now time.Time) {
	log.Println("seeding started (API is already available)...")
	step := func(what string, create func() (int, error)) {
		if count, err := create(); err != nil {
			log.Printf("WARNING: seeding %s: %v", what, err)
		} else {
			log.Printf("seeded %d %s", count, what)
		}
	}
	step("exchanges", func() (int, error) { return seed.SeedExchanges(db) })
	step("stocks", func() (int, error) { return seed.SeedStocks(db, cfg.SeedStockCount) })
	step("futures contracts", func() (int, error) { return seed.SeedFutures(db, cfg.SeedFuturesCount, now) })
	step("forex pairs", func() (int, error) { return seed.SeedForexPairs(db) })
	step("options", func() (int, error) { return seed.SeedOptions(db, cfg.SeedOptionStocks, now) })
	step("listings", func() (int, error) { return seed.SeedListings(db, now) })
	step("agents", func() (int, error) { return seed.SeedAgents(db, cfg.SeedAgentCount) })
	if err := seed.SeedOrderBooks(db); err != nil {
		log.Printf("WARNING: seeding order books: %v", err)
	}
	step("listings with price history", func() (int, error) {
		var listings []model.Listing
		if err := db.Where("expired_at IS NULL").Order("id").Find(&listings).Error; err != nil {
			return 0, err
		}
		return seed.SeedHistory(history, listings, cfg.SeedHistoryDays, now)
	})
	log.Println("seeding complete!")
}
