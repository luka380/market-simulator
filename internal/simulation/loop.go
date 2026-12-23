package simulation

import (
	"context"
	"log"
	"math/rand"
	"net/http"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
)

// maxPriceTicks is how many recent prices the agents can look back on.
const maxPriceTicks = 50

type SimulationLoop struct {
	engine           *orderbook.Engine
	db               *gorm.DB
	agentRepo        *repository.AgentRepository
	listingRepo      *repository.ListingRepository
	exchangeRepo     *repository.ExchangeRepository
	obRepo           *repository.OrderBookRepository
	dailyPriceRepo   *repository.ListingDailyPriceRepository
	settingRepo      *repository.SystemSettingRepository
	priceWriter      *PriceWriter
	agents           map[string]Agent // archetype → Agent implementation
	tickInterval     time.Duration
	orderTTL         time.Duration // agent orders older than this are cancelled
	rng              *rand.Rand
	httpClient       *http.Client                 // for exchanges of banks
	priceTicks       map[uint64][]decimal.Decimal // listingID → last N prices
	lastSnapshotDate time.Time

	// Trades up to lastTradeID are already part of the price history.
	lastTradeID         uint64
	priceHistoryStarted bool
}

func NewSimulationLoop(
	engine *orderbook.Engine,
	db *gorm.DB,
	agentRepo *repository.AgentRepository,
	listingRepo *repository.ListingRepository,
	exchangeRepo *repository.ExchangeRepository,
	obRepo *repository.OrderBookRepository,
	dailyPriceRepo *repository.ListingDailyPriceRepository,
	settingRepo *repository.SystemSettingRepository,
	priceWriter *PriceWriter,
	agents map[string]Agent,
	tickInterval time.Duration,
	orderTTL time.Duration,
	rng *rand.Rand,
	httpClient *http.Client,
) *SimulationLoop {
	return &SimulationLoop{
		engine:         engine,
		db:             db,
		agentRepo:      agentRepo,
		listingRepo:    listingRepo,
		exchangeRepo:   exchangeRepo,
		obRepo:         obRepo,
		dailyPriceRepo: dailyPriceRepo,
		settingRepo:    settingRepo,
		priceWriter:    priceWriter,
		agents:         agents,
		tickInterval:   tickInterval,
		orderTTL:       orderTTL,
		rng:            rng,
		httpClient:     httpClient,
		priceTicks:     make(map[uint64][]decimal.Decimal),
	}
}

func (s *SimulationLoop) Start(ctx context.Context) {
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()
	log.Printf("simulation loop started (interval=%s)", s.tickInterval)
	for {
		select {
		case <-ticker.C:
			s.tick(ctx)
			if interval := s.configuredInterval(); interval != s.tickInterval {
				log.Printf("simulation tick interval changed to %s", interval)
				s.tickInterval = interval
				ticker.Reset(interval)
			}
		case <-ctx.Done():
			log.Println("simulation loop stopped")
			return
		}
	}
}

// configuredInterval returns the tick interval set through the admin API, or
// the current one when none is set.
func (s *SimulationLoop) configuredInterval() time.Duration {
	if val, err := s.settingRepo.Get("simulation_tick_seconds"); err == nil {
		if seconds, err := strconv.Atoi(val); err == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second
		}
	}
	return s.tickInterval
}

func (s *SimulationLoop) tick(_ context.Context) {
	// 1. Load all agents and group by archetype
	allAgents, err := s.agentRepo.ListAll()
	if err != nil {
		log.Printf("WARN: sim tick: load agents: %v", err)
		return
	}

	// 2. Load all listings
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: sim tick: load listings: %v", err)
		return
	}

	// Read exchange hours setting
	hoursOverride := true // default: 24/7 mode (no hours enforcement)
	if val, err := s.settingRepo.Get("exchange_hours_enabled"); err == nil && val == "true" {
		hoursOverride = false // hours enforcement is ON
	}

	// Load all exchanges into a map
	allExchanges, _ := s.exchangeRepo.ListAll()
	exchangeMap := make(map[uint64]*model.StockExchange)
	for i := range allExchanges {
		exchangeMap[allExchanges[i].ID] = &allExchanges[i]
	}

	// Determine which listings are open for agent trading
	now := time.Now()
	openListings := make(map[uint64]bool)
	for _, listing := range listings {
		if hoursOverride {
			openListings[listing.ID] = true
			continue
		}
		if listing.SecurityType == "forex" {
			weekday := now.Weekday()
			openListings[listing.ID] = weekday != time.Saturday && weekday != time.Sunday
			continue
		}
		exch, ok := exchangeMap[listing.ExchangeID]
		if !ok {
			openListings[listing.ID] = true
			continue
		}
		openListings[listing.ID] = IsExchangeOpen(exch, now)
	}

	// 3. Build market data snapshots
	bestPrices, err := s.obRepo.BestPrices()
	if err != nil {
		log.Printf("WARN: sim tick: load best prices: %v", err)
		return
	}
	marketData := make(map[uint64]ListingSnapshot, len(listings))
	for _, listing := range listings {
		// Bootstrap price ticks from listing price if empty
		ticks := s.priceTicks[listing.ID]
		if len(ticks) == 0 && !listing.Price.IsZero() {
			// Seed with 10 copies of the current price so agents can start analyzing immediately
			for j := 0; j < 10; j++ {
				ticks = append(ticks, listing.Price)
			}
			s.priceTicks[listing.ID] = ticks
		}

		marketData[listing.ID] = ListingSnapshot{
			ListingID:  listing.ID,
			BestBid:    bestPrices[listing.ID].Bid,
			BestAsk:    bestPrices[listing.ID].Ask,
			LastPrice:  listing.Price,
			Volume:     listing.Volume,
			PriceTicks: ticks,
		}
	}

	// Read fast mode multiplier
	fastMultiplier := 1.0
	if val, err := s.settingRepo.Get("fast_mode_multiplier"); err == nil {
		if parsed, err := strconv.ParseFloat(val, 64); err == nil && parsed >= 0.1 && parsed <= 10.0 {
			fastMultiplier = parsed
		}
	}

	// 4. Select ~20% of agents randomly for this tick, scaled by fast multiplier
	selectedCount := int(float64(len(allAgents)) * 0.2 * fastMultiplier)
	if selectedCount > len(allAgents) {
		selectedCount = len(allAgents)
	}
	if selectedCount < 1 {
		selectedCount = 1
	}
	perm := s.rng.Perm(len(allAgents))

	totalTrades := 0

	for i := 0; i < selectedCount && i < len(perm); i++ {
		agent := allAgents[perm[i]]

		agentImpl, ok := s.agents[agent.Archetype]
		if !ok {
			continue
		}

		// Load agent holdings
		holdings, _ := s.agentRepo.ListHoldings(agent.ID)

		// Get agent decisions
		actions := agentImpl.Decide(&agent, holdings, marketData, fastMultiplier)

		// Execute each action
		for _, action := range actions {
			// Skip if the listing's exchange is closed
			if !openListings[action.ListingID] {
				continue
			}

			direction := action.Direction // already "bid" or "ask"

			entry := &model.OrderBookEntry{
				ListingID:         action.ListingID,
				Direction:         direction,
				OrderType:         action.OrderType,
				Quantity:          action.Quantity,
				RemainingQuantity: action.Quantity,
				AgentID:           &agent.ID,
				Status:            "active",
			}
			if action.OrderType == "limit" {
				price := action.Price
				entry.Price = &price
			}

			_, trades, err := s.engine.SubmitOrder(entry)
			if err != nil {
				continue
			}

			totalTrades += len(trades)
		}
	}

	// 5. Update price ticks and write the price history
	s.recordPrices()

	// 6. Trigger stop orders
	withStops, err := s.obRepo.ListingsWithStops()
	if err != nil {
		log.Printf("WARN: sim tick: load stop orders: %v", err)
	}
	for _, listingID := range withStops {
		if _, err := s.engine.CheckAndTriggerStops(listingID); err != nil {
			log.Printf("WARN: sim tick: stop orders of listing %d: %v", listingID, err)
		}
	}

	log.Printf("tick: %d agents, %d trades, %d ms", selectedCount, totalTrades, time.Since(now).Milliseconds())

	// Cleanup stale agent orders
	s.cleanupStaleAgentOrders(s.orderTTL)

	// External exchange trading
	s.tickExternalExchanges()

	// Check for daily snapshot
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if s.lastSnapshotDate.Before(today) {
		s.takeDailySnapshot(today)
		s.lastSnapshotDate = today
	}
}

// recordPrices adds the current price of every listing to the ticks the agents
// analyse and to the price history.
func (s *SimulationLoop) recordPrices() {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: record prices: load listings: %v", err)
		return
	}
	for _, listing := range listings {
		ticks := append(s.priceTicks[listing.ID], listing.Price)
		if len(ticks) > maxPriceTicks {
			ticks = ticks[len(ticks)-maxPriceTicks:]
		}
		s.priceTicks[listing.ID] = ticks
	}
	points, err := s.pricePoints(listings, time.Now())
	if err != nil {
		log.Printf("WARN: record prices: %v", err)
		return
	}
	s.priceWriter.Write(points)
}

func (s *SimulationLoop) takeDailySnapshot(date time.Time) {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: daily snapshot: load listings: %v", err)
		return
	}

	prices := make([]model.ListingDailyPrice, 0, len(listings))
	for _, listing := range listings {
		prices = append(prices, model.ListingDailyPrice{
			ListingID: listing.ID,
			Date:      date,
			Open:      listing.Price, // simplified: use current as both open and close
			High:      listing.High,
			Low:       listing.Low,
			Close:     listing.Price,
			Volume:    listing.Volume,
		})
	}
	count, err := s.dailyPriceRepo.CreateMissing(prices)
	if err != nil {
		log.Printf("WARN: daily snapshot: %v", err)
	}

	log.Printf("daily snapshot: recorded %d listing prices for %s", count, date.Format("2006-01-02"))
}

// cleanupStaleAgentOrders cancels agent orders older than ttl and unlocks their reserved funds.
func (s *SimulationLoop) cleanupStaleAgentOrders(ttl time.Duration) {
	var stale []model.OrderBookEntry
	if err := s.db.Select("id", "listing_id").
		Where("agent_id IS NOT NULL AND status = 'active' AND created_at < ?", time.Now().Add(-ttl)).
		Find(&stale).Error; err != nil {
		log.Printf("WARN: cleanup: load stale orders: %v", err)
		return
	}
	count := 0
	for _, order := range stale {
		cancelled, err := s.engine.CancelStaleAgentOrder(order.ListingID, order.ID)
		if err != nil {
			log.Printf("WARN: cleanup stale order %d: %v", order.ID, err)
		}
		if cancelled {
			count++
		}
	}
	if count > 0 {
		log.Printf("cleaned up %d stale agent orders", count)
	}
}

// tickExternalExchanges allows agents to trade on registered external bank exchanges
// when the admin switches are enabled.
func (s *SimulationLoop) tickExternalExchanges() {
	buyEnabled := false
	sellEnabled := false
	if val, err := s.settingRepo.Get("agent_external_buy_enabled"); err == nil && val == "true" {
		buyEnabled = true
	}
	if val, err := s.settingRepo.Get("agent_external_sell_enabled"); err == nil && val == "true" {
		sellEnabled = true
	}
	if !buyEnabled && !sellEnabled {
		return
	}

	var externals []model.ExternalExchange
	s.db.Where("active = true").Find(&externals)
	if len(externals) == 0 {
		return
	}

	allAgents, err := s.agentRepo.ListAll()
	if err != nil || len(allAgents) == 0 {
		return
	}

	externalCount := len(allAgents) / 20 // ~5%
	if externalCount < 1 {
		externalCount = 1
	}
	perm := s.rng.Perm(len(allAgents))

	for i := 0; i < externalCount && i < len(perm); i++ {
		agent := allAgents[perm[i]]
		ext := externals[s.rng.Intn(len(externals))]
		client := protocol.NewClient(s.httpClient, ext.BaseURL, ext.ProtocolKey)

		stocks, err := client.ListStocks()
		if err != nil || len(stocks) == 0 {
			continue
		}

		stock := stocks[s.rng.Intn(len(stocks))]

		if buyEnabled && agent.AvailableCash().GreaterThan(stock.Price.Mul(decimal.NewFromInt(5))) {
			qty := int64(1 + s.rng.Intn(5))
			reservation, err := client.Reserve(stock.Ticker, "buy", qty)
			if err != nil {
				continue
			}
			if agent.AvailableCash().LessThan(reservation.TotalCost) {
				_ = client.Cancel(reservation.ReservationID)
				continue
			}
			log.Printf("agent %d reserved %d %s on external exchange %s", agent.ID, qty, stock.Ticker, ext.Name)
		}
	}
}
