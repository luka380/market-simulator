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
	hoursOverride := false
	if val, err := s.settingRepo.Get("exchange_hours_enabled"); err == nil && val == "false" {
		hoursOverride = true // override is ON → all exchanges act as 24/7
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

		marketData[listing.ID] = ListingSnapshot{
			ListingID:  listing.ID,
			BestBid:    bb,
			BestAsk:    ba,
			LastPrice:  listing.Price,
			Volume:     listing.Volume,
			PriceTicks: s.priceTicks[listing.ID],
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

			// Process trades: update agent holdings and cash
			for _, trade := range trades {
				s.processAgentTrade(&agent, &trade, direction)

				// Update listing price
				_ = s.engine.UpdateListingPrice(trade.ListingID, trade.Price, trade.Quantity)

				// Check if any bank orders got filled
				s.checkBankOrderFills(&trade)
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

	if totalTrades > 0 {
		log.Printf("tick: processed %d agents, %d trades", selectedCount, totalTrades)
	}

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

// processAgentTrade updates agent cash and holdings after a trade
func (s *SimulationLoop) processAgentTrade(agent *model.SimAgent, trade *model.Trade, direction string) {
	cost := trade.Price.Mul(decimal.NewFromInt(trade.Quantity))

	if direction == "bid" {
		// Bought: reduce cash, increase holdings
		newCash := agent.CashBalance.Sub(cost)
		_ = s.agentRepo.UpdateCash(agent.ID, newCash)
		agent.CashBalance = newCash

		holding, err := s.agentRepo.GetHolding(agent.ID, trade.ListingID)
		if err != nil {
			// New holding
			_ = s.agentRepo.UpsertHolding(&model.SimAgentHolding{
				AgentID:     agent.ID,
				ListingID:   trade.ListingID,
				Quantity:    trade.Quantity,
				AvgBuyPrice: trade.Price,
			})
		} else {
			// Update existing
			totalCost := holding.AvgBuyPrice.Mul(decimal.NewFromInt(holding.Quantity)).Add(cost)
			newQty := holding.Quantity + trade.Quantity
			holding.Quantity = newQty
			holding.AvgBuyPrice = totalCost.Div(decimal.NewFromInt(newQty))
			_ = s.agentRepo.UpsertHolding(holding)
		}
	} else {
		// Sold: increase cash, decrease holdings
		newCash := agent.CashBalance.Add(cost)
		_ = s.agentRepo.UpdateCash(agent.ID, newCash)
		agent.CashBalance = newCash

		holding, err := s.agentRepo.GetHolding(agent.ID, trade.ListingID)
		if err == nil && holding != nil {
			holding.Quantity -= trade.Quantity
			if holding.Quantity <= 0 {
				holding.Quantity = 0
			}
			_ = s.agentRepo.UpsertHolding(holding)
		}
	}
}

// checkBankOrderFills checks if a trade filled any bank orders and records fills
func (s *SimulationLoop) checkBankOrderFills(trade *model.Trade) {
	// Check buy entry
	s.recordBankFillIfNeeded(trade, trade.BuyEntryID)
	// Check sell entry
	s.recordBankFillIfNeeded(trade, trade.SellEntryID)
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
}
