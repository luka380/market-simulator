package simulation

import (
	"context"
	"log"
	"math/rand"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
)

type SimulationLoop struct {
	engine           *orderbook.Engine
	db               *gorm.DB
	agentRepo        *repository.AgentRepository
	listingRepo      *repository.ListingRepository
	exchangeRepo     *repository.ExchangeRepository
	obRepo           *repository.OrderBookRepository
	bankOrderRepo    *repository.BankOrderRepository
	dailyPriceRepo   *repository.ListingDailyPriceRepository
	settingRepo      *repository.SystemSettingRepository
	priceWriter      *PriceWriter
	agents           map[string]Agent            // archetype → Agent implementation
	wsManager        *protocol.WSManager
	stockRepo        *repository.StockRepository
	tickInterval     time.Duration
	priceTicks       map[uint64][]decimal.Decimal // listingID → last N prices
	lastSnapshotDate time.Time
}

func NewSimulationLoop(
	engine *orderbook.Engine,
	db *gorm.DB,
	agentRepo *repository.AgentRepository,
	listingRepo *repository.ListingRepository,
	exchangeRepo *repository.ExchangeRepository,
	obRepo *repository.OrderBookRepository,
	bankOrderRepo *repository.BankOrderRepository,
	dailyPriceRepo *repository.ListingDailyPriceRepository,
	settingRepo *repository.SystemSettingRepository,
	priceWriter *PriceWriter,
	agents map[string]Agent,
	tickInterval time.Duration,
	wsManager *protocol.WSManager,
	stockRepo *repository.StockRepository,
) *SimulationLoop {
	return &SimulationLoop{
		engine:         engine,
		db:             db,
		agentRepo:      agentRepo,
		listingRepo:    listingRepo,
		exchangeRepo:   exchangeRepo,
		obRepo:         obRepo,
		bankOrderRepo:  bankOrderRepo,
		dailyPriceRepo: dailyPriceRepo,
		settingRepo:    settingRepo,
		priceWriter:    priceWriter,
		agents:         agents,
		tickInterval:   tickInterval,
		wsManager:      wsManager,
		stockRepo:      stockRepo,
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
		case <-ctx.Done():
			log.Println("simulation loop stopped")
			return
		}
	}
}

func (s *SimulationLoop) tick(ctx context.Context) {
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
	marketData := make(map[uint64]ListingSnapshot)
	for _, listing := range listings {
		bestBid, _ := s.obRepo.BestBid(listing.ID)
		bestAsk, _ := s.obRepo.BestAsk(listing.ID)

		bb := decimal.Zero
		if bestBid != nil {
			bb = *bestBid
		}
		ba := decimal.Zero
		if bestAsk != nil {
			ba = *bestAsk
		}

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
			BestBid:    bb,
			BestAsk:    ba,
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
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	selectedCount := int(float64(len(allAgents)) * 0.2 * fastMultiplier)
	if selectedCount > len(allAgents) {
		selectedCount = len(allAgents)
	}
	if selectedCount < 1 {
		selectedCount = 1
	}
	perm := rng.Perm(len(allAgents))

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

		if len(actions) > 0 {
			log.Printf("DEBUG: agent %d (%s) produced %d actions", agent.ID, agent.Archetype, len(actions))
		}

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
				log.Printf("WARN: agent %d order rejected: %v", agent.ID, err)
				continue
			}

			totalTrades += len(trades)

			// Process trades
			for _, trade := range trades {
				// Update listing price
				_ = s.engine.UpdateListingPrice(trade.ListingID, trade.Price, trade.Quantity)

				// Check if any bank orders got filled
				s.checkBankOrderFills(&trade)

				// Broadcast events via WebSocket
				if s.wsManager != nil {
					tradeListing, _ := s.listingRepo.GetByID(trade.ListingID)
					ticker := ""
					if tradeListing != nil && tradeListing.SecurityType == "stock" {
						if st, err := s.stockRepo.GetByID(tradeListing.SecurityID); err == nil {
							ticker = st.Ticker
						}
					}
					if tradeListing != nil {
						s.wsManager.BroadcastToExchange(tradeListing.ExchangeID, protocol.WSEvent{
							Event: "trade",
							Data: map[string]interface{}{
								"listing_id": trade.ListingID, "ticker": ticker,
								"price": trade.Price, "quantity": trade.Quantity,
								"executed_at": trade.ExecutedAt,
							},
						}, ticker)
						s.wsManager.BroadcastToExchange(tradeListing.ExchangeID, protocol.WSEvent{
							Event: "price_update",
							Data: map[string]interface{}{
								"listing_id": trade.ListingID, "ticker": ticker, "price": trade.Price,
							},
						}, ticker)
					}
				}
			}
		}
	}

	// 5. Update price ticks and write snapshots
	for _, listing := range listings {
		// Reload listing for latest price
		updatedListing, err := s.listingRepo.GetByID(listing.ID)
		if err != nil {
			continue
		}

		ticks := s.priceTicks[listing.ID]
		ticks = append(ticks, updatedListing.Price)
		if len(ticks) > 50 {
			ticks = ticks[len(ticks)-50:]
		}
		s.priceTicks[listing.ID] = ticks

		// Write to InfluxDB
		s.priceWriter.WritePriceSnapshot(updatedListing)
	}

	// 6. Trigger stop orders
	for _, listing := range listings {
		_, _ = s.engine.CheckAndTriggerStops(listing.ID)
	}

	log.Printf("tick: %d agents, %d trades", selectedCount, totalTrades)

	// Cleanup stale agent orders
	s.cleanupStaleAgentOrders(5 * time.Minute)

	// External exchange trading
	s.tickExternalExchanges()

	// Check for daily snapshot
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if s.lastSnapshotDate.Before(today) {
		s.takeDailySnapshot(today)
		s.lastSnapshotDate = today
	}
}

func (s *SimulationLoop) takeDailySnapshot(date time.Time) {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: daily snapshot: load listings: %v", err)
		return
	}

	count := 0
	for _, listing := range listings {
		dp := &model.ListingDailyPrice{
			ListingID: listing.ID,
			Date:      date,
			Open:      listing.Price, // simplified: use current as both open and close
			High:      listing.High,
			Low:       listing.Low,
			Close:     listing.Price,
			Volume:    listing.Volume,
		}
		if err := s.dailyPriceRepo.Create(dp); err != nil {
			continue // skip duplicates
		}
		count++
	}

	log.Printf("daily snapshot: recorded %d listing prices for %s", count, date.Format("2006-01-02"))
}

// cleanupStaleAgentOrders cancels agent orders older than ttl and unlocks their reserved funds.
func (s *SimulationLoop) cleanupStaleAgentOrders(ttl time.Duration) {
	cutoff := time.Now().Add(-ttl)
	var staleOrders []model.OrderBookEntry
	s.db.Where("agent_id IS NOT NULL AND status = 'active' AND created_at < ?", cutoff).Find(&staleOrders)
	if len(staleOrders) == 0 {
		return
	}
	for _, order := range staleOrders {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := s.engine.UnlockAgentOrder(tx, &order); err != nil {
				return err
			}
			order.Status = "cancelled"
			return tx.Save(&order).Error
		})
		if err != nil {
			log.Printf("WARN: cleanup stale order %d: %v", order.ID, err)
		}
	}
	log.Printf("cleaned up %d stale agent orders", len(staleOrders))
}

// checkBankOrderFills checks if a trade filled any bank orders and records fills
func (s *SimulationLoop) checkBankOrderFills(trade *model.Trade) {
	// Check buy entry
	s.recordBankFillIfNeeded(trade, trade.BuyEntryID)
	// Check sell entry
	s.recordBankFillIfNeeded(trade, trade.SellEntryID)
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

	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	externalCount := len(allAgents) / 20 // ~5%
	if externalCount < 1 {
		externalCount = 1
	}
	perm := rng.Perm(len(allAgents))

	for i := 0; i < externalCount && i < len(perm); i++ {
		agent := allAgents[perm[i]]
		ext := externals[rng.Intn(len(externals))]
		client := protocol.NewClient(ext.BaseURL, ext.ProtocolKey)

		stocks, err := client.ListStocks()
		if err != nil || len(stocks) == 0 {
			continue
		}

		stock := stocks[rng.Intn(len(stocks))]

		if buyEnabled && agent.AvailableCash().GreaterThan(stock.Price.Mul(decimal.NewFromInt(5))) {
			qty := int64(1 + rng.Intn(5))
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

func (s *SimulationLoop) recordBankFillIfNeeded(trade *model.Trade, entryID uint64) {
	var entry model.OrderBookEntry
	if err := s.db.First(&entry, entryID).Error; err != nil {
		return
	}
	if entry.BankOrderID == nil {
		return // not a bank order
	}

	bankOrder, err := s.bankOrderRepo.GetByID(*entry.BankOrderID)
	if err != nil {
		return
	}

	cost := trade.Price.Mul(decimal.NewFromInt(trade.Quantity))
	fill := &model.BankOrderFill{
		BankOrderID: bankOrder.ID,
		TradeID:     trade.ID,
		Price:       trade.Price,
		Quantity:    trade.Quantity,
		TotalCost:   cost,
		FilledAt:    trade.ExecutedAt,
	}
	_ = s.bankOrderRepo.CreateFill(fill)

	bankOrder.FilledQuantity += trade.Quantity
	if bankOrder.FilledQuantity >= bankOrder.Quantity {
		bankOrder.Status = "filled"
	} else {
		bankOrder.Status = "partial"
	}
	_ = s.bankOrderRepo.Update(bankOrder)

	if s.wsManager != nil {
		s.wsManager.SendToBank(bankOrder.BankID, protocol.WSEvent{
			Event: "order_fill",
			Data: map[string]interface{}{
				"order_id": bankOrder.ID,
				"fill": map[string]interface{}{
					"price": trade.Price, "quantity": trade.Quantity,
					"total_cost": cost, "filled_at": trade.ExecutedAt,
				},
				"order_status":       bankOrder.Status,
				"filled_quantity":    bankOrder.FilledQuantity,
				"remaining_quantity": bankOrder.Quantity - bankOrder.FilledQuantity,
			},
		})
	}
}
