package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/market-simulator/internal/app"
	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/clock"
	"github.com/market-simulator/internal/config"
	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/simulation"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	log.Println("Market Simulator starting...")

	// Connect to PostgreSQL
	db, err := gorm.Open(postgres.Open(cfg.DSN()), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	log.Println("connected to database")

	if err := repository.HashStoredAPIKeys(db); err != nil {
		log.Fatalf("converting stored API keys failed: %v", err)
	}

	// AutoMigrate all models
	if err := db.AutoMigrate(model.All()...); err != nil {
		log.Fatalf("auto-migration failed: %v", err)
	}
	log.Println("database migrated")

	if err := repository.UpgradeSettlements(db); err != nil {
		log.Fatalf("converting stored settlements failed: %v", err)
	}

	// Drop the exchange_id column from stocks if it exists (multi-exchange migration)
	if db.Migrator().HasColumn(&model.Stock{}, "exchange_id") {
		if err := db.Migrator().DropColumn(&model.Stock{}, "exchange_id"); err != nil {
			log.Printf("WARNING: could not drop exchange_id from stocks: %v", err)
		} else {
			log.Println("migrated: dropped exchange_id from stocks table")
		}
	}

	if err := repository.NewMarketTotalRepository(db).Start(); err != nil {
		log.Fatalf("recording the market totals failed: %v", err)
	}

	// InfluxDB connects on first use; without it only price history is missing
	influxClient := influx.NewClient(cfg.InfluxURL, cfg.InfluxToken, cfg.InfluxOrg, cfg.InfluxBucket)
	defer influxClient.Close()
	// Redis is optional; without it everything is read from the database
	redisCache := cache.New(cfg.RedisAddr, cfg.RedisPassword)
	defer redisCache.Close()

	settings := repository.NewSystemSettingRepository(db)
	lastTime, _ := settings.Get(simulation.SettingMarketTime) // empty on the first start
	marketClock := clock.New(clock.Resume(lastTime), cfg.MarketClockSpeed)
	log.Printf("market time is %s, speed %d", marketClock.Now().Format(time.RFC3339), cfg.MarketClockSpeed)
	// The admin API can change this later; the environment sets the first value.
	if _, err := settings.Get("exchange_hours_enabled"); errors.Is(err, gorm.ErrRecordNotFound) {
		if err := settings.Set("exchange_hours_enabled", strconv.FormatBool(cfg.ExchangeHoursEnabled)); err != nil {
			log.Printf("WARNING: store exchange hours setting: %v", err)
		}
	}

	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	simulator := app.New(db, app.Options{
		Influx: influxClient, Cache: redisCache, Now: marketClock.Now,
		AdminKey: cfg.AdminAPIKey, SelfURL: cfg.SelfBaseURL, RateLimitPerMinute: cfg.RateLimitPerMinute,
		Callbacks: protocol.NewHTTPClient(cfg.AllowPrivateCallbacks), AllowPrivateSockets: cfg.AllowPrivateCallbacks,
		ReservationTTL: seconds(cfg.ReservationTTLSeconds), SettlementTimeout: seconds(cfg.SettlementTimeoutSeconds),
		AgentOrderTTL: seconds(cfg.AgentOrderTTLSeconds), Retention: time.Duration(cfg.RetentionDays) * 24 * time.Hour,
		Seed: time.Now().UnixNano(),
	})

	// HTTP server
	srv := &http.Server{
		Addr:    ":" + cfg.HTTPPort,
		Handler: simulator.Router,
		// Slow clients must not be able to hold connections open.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	// Start HTTP server immediately (API available while seeding runs in background)
	go func() {
		log.Printf("listening on :%s", cfg.HTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Start background loops
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	simulator.Start(ctx)

	// The API answers while the market is still being created.
	go func() {
		seedMarket(db, influxClient, cfg, marketClock.Now())
		log.Println("simulation loop started")
		simulator.Simulation(seconds(cfg.SimulationTickSeconds)).Start(ctx)
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down...")
	cancel() // stop background loops

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("forced shutdown: %v", err)
	}

	log.Println("server stopped")
}
