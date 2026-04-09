package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/config"
	"github.com/market-simulator/internal/handler"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/seed"
	"github.com/market-simulator/internal/service"
)

func main() {
	cfg := config.Load()
	log.Println("Market Simulator starting...")

	// Connect to PostgreSQL
	db, err := gorm.Open(postgres.Open(cfg.DSN()), &gorm.Config{})
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	log.Println("connected to database")

	// AutoMigrate all models
	if err := db.AutoMigrate(
		&model.StockExchange{},
		&model.Stock{},
		&model.FuturesContract{},
		&model.ForexPair{},
		&model.Option{},
		&model.Listing{},
		&model.ListingDailyPrice{},
		&model.OrderBookEntry{},
		&model.Trade{},
		&model.SimAgent{},
		&model.SimAgentHolding{},
		&model.Bank{},
		&model.BankOrder{},
		&model.BankOrderFill{},
		&model.Reservation{},
		&model.ReservationMatch{},
		&model.SystemSetting{},
	); err != nil {
		log.Fatalf("auto-migration failed: %v", err)
	}
	log.Println("database migrated")

	// Seed exchanges
	count, err := seed.LoadExchangesFromCSV(db, "data/ISO10383_MIC.csv")
	if err != nil {
		log.Printf("WARNING: exchange seeding: %v", err)
	} else {
		log.Printf("seeded %d exchanges", count)
	}

	// Seed stocks
	stockCount, err := seed.SeedStocks(db, cfg.SeedStockCount)
	if err != nil {
		log.Printf("WARNING: stock seeding: %v", err)
	} else {
		log.Printf("seeded %d stocks", stockCount)
	}

	// Seed futures
	futuresCount, err := seed.SeedFutures(db, cfg.SeedFuturesCount)
	if err != nil {
		log.Printf("WARNING: futures seeding: %v", err)
	} else {
		log.Printf("seeded %d futures contracts", futuresCount)
	}

	// Seed forex pairs
	forexCount, err := seed.SeedForexPairs(db)
	if err != nil {
		log.Printf("WARNING: forex seeding: %v", err)
	} else {
		log.Printf("seeded %d forex pairs", forexCount)
	}

	// Seed options (for top 50 stocks)
	optionCount, err := seed.SeedOptions(db, 50)
	if err != nil {
		log.Printf("WARNING: option seeding: %v", err)
	} else {
		log.Printf("seeded %d options", optionCount)
	}

	// Seed listings for all securities
	listingCount, err := seed.SeedListings(db)
	if err != nil {
		log.Printf("WARNING: listing seeding: %v", err)
	} else {
		log.Printf("seeded %d listings", listingCount)
	}

	// Seed agents
	agentCount, err := seed.SeedAgents(db, cfg.SeedAgentCount)
	if err != nil {
		log.Printf("WARNING: agent seeding: %v", err)
	} else {
		log.Printf("seeded %d agents", agentCount)
	}

	// Repositories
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

	// Matching engine
	engine := orderbook.NewEngine(db, obRepo, tradeRepo, listingRepo)

	// Seed order books (must be after engine and agents)
	if err := seed.SeedOrderBooks(db, engine); err != nil {
		log.Printf("WARNING: order book seeding: %v", err)
	} else {
		log.Println("order book seeded")
	}

	// Services
	exchangeSvc := service.NewExchangeService(exchangeRepo)
	securitySvc := service.NewSecurityService(stockRepo, futuresRepo, forexRepo, optionRepo, listingRepo)
	listingSvc := service.NewListingService(listingRepo)
	resTTL := time.Duration(cfg.ReservationTTLSeconds) * time.Second
	marketSvc := service.NewMarketService(engine, db, obRepo, resRepo, bankOrderRepo, resTTL)

	// Handlers
	bankHandler := handler.NewBankHandler(bankRepo)
	exchangeHandler := handler.NewExchangeHandler(exchangeSvc)
	securityHandler := handler.NewSecurityHandler(securitySvc)
	listingHandler := handler.NewListingHandler(listingSvc)
	marketHandler := handler.NewMarketHandler(marketSvc)
	dailyPriceRepo := repository.NewListingDailyPriceRepository(db)
	historySvc := service.NewHistoryService(nil, dailyPriceRepo)
	historyHandler := handler.NewHistoryHandler(historySvc)
	settingRepo := repository.NewSystemSettingRepository(db)
	agentRepo := repository.NewAgentRepository(db)
	adminSvc := service.NewAdminService(db, settingRepo, agentRepo)
	adminHandler := handler.NewAdminHandler(adminSvc)

	// Auth middleware
	authMW := middleware.APIKeyAuth(bankRepo)

	// Set up router
	r := handler.SetupRouter(bankHandler, exchangeHandler, securityHandler, listingHandler, marketHandler, historyHandler, adminHandler, authMW)

	// HTTP server
	srv := &http.Server{
		Addr:    ":" + cfg.HTTPPort,
		Handler: r,
	}

	// Start reservation expiry loop
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go marketSvc.StartExpiryLoop(ctx)

	// Start server in goroutine
	go func() {
		log.Printf("listening on :%s", cfg.HTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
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
