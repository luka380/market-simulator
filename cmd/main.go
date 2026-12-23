package main

import (
	"context"
	"errors"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/clock"
	"github.com/market-simulator/internal/config"
	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/handler"
	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/seed"
	"github.com/market-simulator/internal/service"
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

	// Repositories (created before seeding so API can start immediately)
	exchangeRepo := repository.NewExchangeRepository(db)
	stockRepo := repository.NewStockRepository(db)
	futuresRepo := repository.NewFuturesRepository(db)
	forexRepo := repository.NewForexRepository(db)
	optionRepo := repository.NewOptionRepository(db)
	listingRepo := repository.NewListingRepository(db)
	bankRepo := repository.NewBankRepository(db)
	obRepo := repository.NewOrderBookRepository(db)
	tradeRepo := repository.NewTradeRepository(db)
	resRepo := repository.NewReservationRepository(db)
	bankOrderRepo := repository.NewBankOrderRepository(db)
	agentRepo := repository.NewAgentRepository(db)
	extExchRepo := repository.NewExternalExchangeRepository(db)
	settlementRepo := repository.NewProtocolSettlementRepository(db)

	// Matching engine
	engine := orderbook.NewEngine(db, obRepo, tradeRepo, listingRepo, agentRepo)

	// InfluxDB connects on first use; without it only price history is missing
	influxClient := influx.NewClient(cfg.InfluxURL, cfg.InfluxToken, cfg.InfluxOrg, cfg.InfluxBucket)
	log.Println("InfluxDB client initialized")

	// Redis is optional; without it everything is read from the database
	redisCache := cache.New(cfg.RedisAddr, cfg.RedisPassword)
	redisCache.Listen(engine)

	// Services
	exchangeSvc := service.NewExchangeService(exchangeRepo)
	securitySvc := service.NewSecurityService(stockRepo, futuresRepo, forexRepo, optionRepo, listingRepo)
	listingSvc := service.NewListingService(listingRepo, exchangeRepo, redisCache)
	resTTL := time.Duration(cfg.ReservationTTLSeconds) * time.Second
	marketSvc := service.NewMarketService(engine, db, resRepo, bankOrderRepo, resTTL)
	settingRepo := repository.NewSystemSettingRepository(db)
	lastTime, _ := settingRepo.Get(simulation.SettingMarketTime) // empty on the first start
	marketClock := clock.New(clock.Resume(lastTime), cfg.MarketClockSpeed)
	log.Printf("market time is %s, speed %d", marketClock.Now().Format(time.RFC3339), cfg.MarketClockSpeed)
	historySvc := service.NewHistoryService(influxClient, marketClock.Now)
	adminSvc := service.NewAdminService(db, settingRepo, agentRepo)
	// The admin API can change this later; the environment sets the first value.
	if _, err := settingRepo.Get("exchange_hours_enabled"); errors.Is(err, gorm.ErrRecordNotFound) {
		if err := settingRepo.Set("exchange_hours_enabled", strconv.FormatBool(cfg.ExchangeHoursEnabled)); err != nil {
			log.Printf("WARNING: store exchange hours setting: %v", err)
		}
	}

	// WebSocket manager
	wsManager := protocol.NewWSManager()
	callbackClient := protocol.NewHTTPClient(cfg.AllowPrivateCallbacks)
	feed := protocol.NewFeed(db, wsManager, protocol.NewWebhooks(callbackClient, extExchRepo))
	feed.Listen(engine)
	marketSvc.OnReservationExpired(feed.ReservationExpired)

	// Protocol components
	settlementExecutor := protocol.NewSettlementExecutor(marketSvc, settlementRepo, extExchRepo, wsManager, callbackClient,
		time.Duration(cfg.SettlementTimeoutSeconds)*time.Second)
	settlementExecutor.Listen(engine)
	protocolProvider := protocol.NewProviderHandler(listingRepo, stockRepo, exchangeRepo, obRepo, historySvc, marketSvc, settlementExecutor, redisCache)
	callbackHandler := protocol.NewCallbackHandler()
	wsHandler := protocol.NewWSHandler(wsManager, bankRepo, protocolProvider)

	// Handlers
	bankHandler := handler.NewBankHandler(bankRepo)
	exchangeHandler := handler.NewExchangeHandler(exchangeSvc, listingSvc)
	securityHandler := handler.NewSecurityHandler(securitySvc)
	listingHandler := handler.NewListingHandler(listingSvc)
	historyHandler := handler.NewHistoryHandler(historySvc)
	adminHandler := handler.NewAdminHandler(adminSvc)
	registryHandler := handler.NewExchangeRegistryHandler(extExchRepo, exchangeRepo, cfg.SelfBaseURL)

	// Auth middleware
	limiter := middleware.NewRateLimiter(cfg.RateLimitPerMinute)
	authMW := middleware.APIKeyAuth(cache.Banks{Repo: bankRepo, Cache: redisCache}, limiter)

	// Set up router
	r := handler.SetupRouter(bankHandler, exchangeHandler, securityHandler, listingHandler, historyHandler, adminHandler, registryHandler, protocolProvider, callbackHandler, wsHandler, authMW, middleware.AdminAuth(cfg.AdminAPIKey), limiter)

	// HTTP server
	srv := &http.Server{
		Addr:    ":" + cfg.HTTPPort,
		Handler: r,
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
	go marketSvc.StartExpiryLoop(ctx)
	go settlementExecutor.StartTimeoutLoop(ctx)
	if cfg.RetentionDays > 0 {
		go service.NewRetentionService(db, time.Duration(cfg.RetentionDays)*24*time.Hour).Start(ctx)
	}

	// Run seeding in background goroutine
	go func() {
		log.Println("seeding started (API is already available)...")

		count, err := seed.SeedExchanges(db)
		if err != nil {
			log.Printf("WARNING: exchange seeding: %v", err)
		} else {
			log.Printf("seeded %d exchanges", count)
		}

		stockCount, err := seed.SeedStocks(db, cfg.SeedStockCount)
		if err != nil {
			log.Printf("WARNING: stock seeding: %v", err)
		} else {
			log.Printf("seeded %d stocks", stockCount)
		}

		futuresCount, err := seed.SeedFutures(db, cfg.SeedFuturesCount, marketClock.Now())
		if err != nil {
			log.Printf("WARNING: futures seeding: %v", err)
		} else {
			log.Printf("seeded %d futures contracts", futuresCount)
		}

		forexCount, err := seed.SeedForexPairs(db)
		if err != nil {
			log.Printf("WARNING: forex seeding: %v", err)
		} else {
			log.Printf("seeded %d forex pairs", forexCount)
		}

		optionCount, err := seed.SeedOptions(db, cfg.SeedOptionStocks, marketClock.Now())
		if err != nil {
			log.Printf("WARNING: option seeding: %v", err)
		} else {
			log.Printf("seeded %d options", optionCount)
		}

		listingCount, err := seed.SeedListings(db, marketClock.Now())
		if err != nil {
			log.Printf("WARNING: listing seeding: %v", err)
		} else {
			log.Printf("seeded %d listings", listingCount)
		}

		agentCount, err := seed.SeedAgents(db, cfg.SeedAgentCount)
		if err != nil {
			log.Printf("WARNING: agent seeding: %v", err)
		} else {
			log.Printf("seeded %d agents", agentCount)
		}

		if err := seed.SeedOrderBooks(db); err != nil {
			log.Printf("WARNING: order book seeding: %v", err)
		} else {
			log.Println("order book seeded")
		}

		var allListings []model.Listing
		db.Where("expired_at IS NULL").Order("id").Find(&allListings)
		if n, err := seed.SeedHistory(influxClient, allListings, cfg.SeedHistoryDays, marketClock.Now()); err != nil {
			log.Printf("WARNING: history seeding: %v", err)
		} else {
			log.Printf("seeded %d days of price history for %d listings", cfg.SeedHistoryDays, n)
		}

		log.Println("seeding complete!")

		// Start simulation loop after seeding finishes
		priceWriter := simulation.NewPriceWriter(influxClient)
		rng := rand.New(rand.NewSource(time.Now().UnixNano())) // used by the loop's goroutine only
		agentImpls := map[string]simulation.Agent{
			"market_maker":   simulation.NewMarketMakerAgent(rng),
			"day_trader":     simulation.NewDayTraderAgent(rng),
			"institutional":  simulation.NewInstitutionalAgent(rng),
			"trend_follower": simulation.NewTrendFollowerAgent(rng),
		}
		tickInterval := time.Duration(cfg.SimulationTickSeconds) * time.Second
		orderTTL := time.Duration(cfg.AgentOrderTTLSeconds) * time.Second
		simLoop := simulation.NewSimulationLoop(engine, db, agentRepo, listingRepo, exchangeRepo, obRepo, settingRepo, priceWriter, agentImpls, tickInterval, orderTTL, contracts.NewExpirer(db, engine), rng, marketClock.Now)
		go simLoop.Start(ctx)
		log.Println("simulation loop started")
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

	influxClient.Close()
	redisCache.Close()
	log.Println("server stopped")
}
