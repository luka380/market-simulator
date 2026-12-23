// Package app puts the parts of the service together. The program and the tests
// use the same wiring.
package app

import (
	"context"
	"math/rand"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/external"
	"github.com/market-simulator/internal/handler"
	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"github.com/market-simulator/internal/simulation"
)

// Options is what the parts need to know from outside.
type Options struct {
	Influx *influx.Client // nil: no price history
	Cache  *cache.Cache   // nil: no cache
	Now    func() time.Time

	AdminKey           string
	SelfURL            string
	RateLimitPerMinute int

	// Callbacks makes all calls to addresses that came from others.
	Callbacks           *http.Client
	AllowPrivateSockets bool // the same for WebSocket connections
	ReservationTTL      time.Duration
	SettlementTimeout   time.Duration
	AgentOrderTTL       time.Duration
	Retention           time.Duration // zero keeps everything
	Seed                int64         // of all random decisions
}

// App is the whole service except its HTTP server.
type App struct {
	Router      *gin.Engine
	Engine      *orderbook.Engine
	Market      *service.MarketService
	Settlements *protocol.SettlementExecutor
	WebSockets  *protocol.WSManager
	External    *external.Trader

	db      *gorm.DB
	options Options
}

// New wires the service on a migrated database.
func New(db *gorm.DB, o Options) *App {
	exchanges, stocks := repository.NewExchangeRepository(db), repository.NewStockRepository(db)
	listings, banks := repository.NewListingRepository(db), repository.NewBankRepository(db)
	book, agents := repository.NewOrderBookRepository(db), repository.NewAgentRepository(db)
	externalExchanges := repository.NewExternalExchangeRepository(db)

	engine := orderbook.NewEngine(db, book, repository.NewTradeRepository(db), listings, agents)
	o.Cache.Listen(engine)

	market := service.NewMarketService(engine, db, repository.NewReservationRepository(db), repository.NewBankOrderRepository(db), o.ReservationTTL)
	history := service.NewHistoryService(o.Influx, o.Now)
	listingSvc := service.NewListingService(listings, exchanges, o.Cache)
	securities := service.NewSecurityService(stocks, repository.NewFuturesRepository(db), repository.NewForexRepository(db),
		repository.NewOptionRepository(db), listings)
	admin := service.NewAdminService(db, repository.NewSystemSettingRepository(db), agents)

	sockets := protocol.NewWSManager()
	feed := protocol.NewFeed(db, sockets, protocol.NewWebhooks(o.Callbacks, externalExchanges))
	feed.Listen(engine)
	market.OnReservationExpired(feed.ReservationExpired)
	settlements := protocol.NewSettlementExecutor(market, repository.NewProtocolSettlementRepository(db), externalExchanges, sockets,
		o.Callbacks, o.SettlementTimeout)
	settlements.Listen(engine)
	provider := protocol.NewProviderHandler(listings, stocks, exchanges, book, history, market, settlements, o.Cache)

	rng := rand.New(rand.NewSource(o.Seed + 1)) // not the one of the simulation, which runs at the same time
	trader := external.NewTrader(db, external.Options{
		HTTPClient: o.Callbacks, Dialer: protocol.NewWSDialer(o.AllowPrivateSockets), SelfURL: o.SelfURL, OrderTTL: o.AgentOrderTTL,
		Agents: archetypes(rng), Rng: rng,
	})

	limiter := middleware.NewRateLimiter(o.RateLimitPerMinute)
	router := handler.SetupRouter(
		handler.NewBankHandler(banks),
		handler.NewExchangeHandler(service.NewExchangeService(exchanges), listingSvc),
		handler.NewSecurityHandler(securities),
		handler.NewListingHandler(listingSvc),
		handler.NewHistoryHandler(history),
		handler.NewAdminHandler(admin),
		handler.NewExchangeRegistryHandler(externalExchanges, exchanges, o.SelfURL),
		provider,
		external.NewHandler(trader),
		protocol.NewWSHandler(sockets, banks, provider),
		middleware.APIKeyAuth(cache.Banks{Repo: banks, Cache: o.Cache}, limiter),
		middleware.AdminAuth(o.AdminKey),
		limiter,
	)
	return &App{Router: router, Engine: engine, Market: market, Settlements: settlements, WebSockets: sockets, External: trader, db: db, options: o}
}

// archetypes returns the strategies of the agents. They share a source of random
// numbers, so one goroutine at a time may use them.
func archetypes(rng *rand.Rand) map[string]simulation.Agent {
	return map[string]simulation.Agent{
		"market_maker":   simulation.NewMarketMakerAgent(rng),
		"day_trader":     simulation.NewDayTraderAgent(rng),
		"institutional":  simulation.NewInstitutionalAgent(rng),
		"trend_follower": simulation.NewTrendFollowerAgent(rng),
	}
}

// Start runs what works in the background until ctx ends, except the simulation.
func (a *App) Start(ctx context.Context) {
	go a.Market.StartExpiryLoop(ctx)
	go a.Settlements.StartTimeoutLoop(ctx)
	go a.External.Start(ctx)
	if a.options.Retention > 0 {
		go service.NewRetentionService(a.db, a.options.Retention).Start(ctx)
	}
}

// Simulation returns the loop that lets the agents trade. The market has to be
// seeded before it starts.
func (a *App) Simulation(tick time.Duration) *simulation.SimulationLoop {
	o := a.options
	rng := rand.New(rand.NewSource(o.Seed))
	loop := simulation.NewSimulationLoop(a.Engine, a.db, simulation.NewPriceWriter(o.Influx), archetypes(rng),
		tick, o.AgentOrderTTL, contracts.NewExpirer(a.db, a.Engine), rng, o.Now)
	loop.AlsoVisit(a.External)
	return loop
}
