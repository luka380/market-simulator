package simulation

import (
	"context"
	"errors"
	"log"
	"math/rand"
	"slices"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/contracts"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/pricing"
	"github.com/market-simulator/internal/repository"
)

// maxPriceTicks is how many recent prices the agents can look back on.
const maxPriceTicks = 50

type SimulationLoop struct {
	engine       *orderbook.Engine
	db           *gorm.DB
	agentRepo    *repository.AgentRepository
	listingRepo  *repository.ListingRepository
	exchangeRepo *repository.ExchangeRepository
	obRepo       *repository.OrderBookRepository
	settingRepo  *repository.SystemSettingRepository
	priceWriter  *PriceWriter
	agents       map[string]Agent // archetype → Agent implementation
	tickInterval time.Duration
	orderTTL     time.Duration // agent orders older than this are cancelled
	expirer      *contracts.Expirer
	repricer     *contracts.Repricer
	fairValues   *pricing.FairValues
	securities   pricing.Securities
	rng          *rand.Rand
	priceTicks   map[uint64][]decimal.Decimal // listingID → last N prices
	now          func() time.Time             // the market's own time
	external     Visitor                      // nil if agents stay here

	lastTick          time.Time
	marketTimePerTick time.Duration
	trades            int    // in the current tick
	repostedUntil     uint64 // market makers have seen the trades up to this ID

	// Trades up to lastTradeID are already part of the price history.
	lastTradeID         uint64
	priceHistoryStarted bool
	lastPoints          map[uint64]lastPoint // by listing, what the price history knows
}

func NewSimulationLoop(
	engine *orderbook.Engine,
	db *gorm.DB,
	priceWriter *PriceWriter,
	agents map[string]Agent,
	tickInterval time.Duration,
	orderTTL time.Duration,
	expirer *contracts.Expirer,
	rng *rand.Rand,
	now func() time.Time,
) *SimulationLoop {
	return &SimulationLoop{
		engine:       engine,
		db:           db,
		agentRepo:    repository.NewAgentRepository(db),
		listingRepo:  repository.NewListingRepository(db),
		exchangeRepo: repository.NewExchangeRepository(db),
		obRepo:       repository.NewOrderBookRepository(db),
		settingRepo:  repository.NewSystemSettingRepository(db),
		priceWriter:  priceWriter,
		agents:       agents,
		tickInterval: tickInterval,
		orderTTL:     orderTTL,
		expirer:      expirer,
		repricer:     contracts.NewRepricer(db),
		fairValues:   pricing.NewFairValues(rng),
		rng:          rng,
		now:          now,
		priceTicks:   make(map[uint64][]decimal.Decimal),
		lastPoints:   make(map[uint64]lastPoint),
	}
}

// Visitor lets agents trade somewhere else as well. Visit must not wait.
type Visitor interface {
	Visit(agents []model.SimAgent, speed float64)
}

// AlsoVisit gives the agents another place to trade. Call it before Start.
func (s *SimulationLoop) AlsoVisit(v Visitor) { s.external = v }

func (s *SimulationLoop) Start(ctx context.Context) {
	// Quotes that were filled before a restart have had their time to be renewed.
	if err := s.db.Model(&model.Trade{}).Select("COALESCE(MAX(id), 0)").Scan(&s.repostedUntil).Error; err != nil {
		log.Printf("WARN: simulation: load last trade: %v", err)
	}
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
	started, now := time.Now(), s.now()
	if !s.lastTick.IsZero() {
		s.marketTimePerTick = now.Sub(s.lastTick)
	}
	s.lastTick = now
	if err := s.keepTime(now); err != nil {
		log.Printf("WARN: sim tick: trading day: %v", err)
	}
	expired, err := s.expirer.ExpireDue(now)
	if err != nil {
		log.Printf("WARN: sim tick: expired contracts: %v", err)
	}
	for _, listingID := range expired {
		delete(s.priceTicks, listingID)
		delete(s.lastPoints, listingID)
	}

	agents, err := s.agentRepo.ListAll()
	if err != nil {
		log.Printf("WARN: sim tick: load agents: %v", err)
		return
	}
	m, err := s.observe(now)
	if err != nil {
		log.Printf("WARN: sim tick: %v", err)
		return
	}

	speed := 1.0
	if val, err := s.settingRepo.Get("fast_mode_multiplier"); err == nil {
		if parsed, err := strconv.ParseFloat(val, 64); err == nil && parsed >= 0.1 && parsed <= 10.0 {
			speed = parsed
		}
	}
	// About a fifth of the agents act in each tick, more in fast mode.
	selected := min(max(int(float64(len(agents))*0.2*speed), 1), len(agents))
	for _, i := range s.rng.Perm(len(agents))[:selected] {
		s.act(&agents[i], m, speed)
	}
	if s.external != nil {
		s.external.Visit(agents, speed)
	}
	s.closeDayTraders(agents, m, speed)
	s.repostQuotes(m, speed)

	s.refreshPrices(m)
	s.triggerStops()
	s.recordPrices(now)
	if changed, err := s.repricer.Reprice(now, stockPrices(m.listings)); err != nil {
		log.Printf("WARN: sim tick: options: %v", err)
	} else if changed {
		s.securities.Options = nil // load the new values in the next tick
	}

	log.Printf("tick: %d agents, %d trades, %d ms", selected, s.trades, time.Since(started).Milliseconds())
	s.trades = 0
	s.cleanupStaleAgentOrders(s.orderTTL)
}

// view returns what an agent sees of the market. It loads the agent's current
// balance, because trades with others change it during a tick.
func (s *SimulationLoop) view(agentID uint64, m *market, speed float64) (View, error) {
	agent, err := s.agentRepo.GetByID(agentID)
	if err != nil {
		return View{}, err
	}
	holdings, err := s.agentRepo.ListHoldings(agentID)
	if err != nil {
		return View{}, err
	}
	orders, err := s.obRepo.ActiveByAgent(agentID)
	if err != nil {
		return View{}, err
	}
	return View{Agent: agent, Holdings: holdings, Orders: orders, Market: m.snapshots, Speed: speed}, nil
}

// act lets one agent look at the market and place its orders.
func (s *SimulationLoop) act(agent *model.SimAgent, m *market, speed float64) {
	impl, ok := s.agents[agent.Archetype]
	if !ok {
		return
	}
	view, err := s.view(agent.ID, m, speed)
	if err != nil {
		log.Printf("WARN: sim tick: agent %d: %v", agent.ID, err)
		return
	}
	s.execute(agent.ID, impl.Decide(view), m)
}

// execute carries out what an agent decided, as far as the exchanges are open.
func (s *SimulationLoop) execute(agentID uint64, actions []AgentAction, m *market) {
	for _, action := range actions {
		if _, open := m.snapshots[action.ListingID]; !open {
			continue
		}
		if action.Cancel != 0 {
			if _, err := s.engine.CancelStaleAgentOrder(action.ListingID, action.Cancel); err != nil {
				log.Printf("WARN: cancel order %d: %v", action.Cancel, err)
			}
			continue
		}
		quantity := min(action.Quantity, orderbook.MaxQuantity)
		if action.OrderType == "limit" && action.Price.IsPositive() {
			quantity = min(quantity, orderbook.MaxValue.Div(action.Price).IntPart())
		}
		entry := &model.OrderBookEntry{
			ListingID:         action.ListingID,
			Direction:         action.Direction,
			OrderType:         action.OrderType,
			Quantity:          quantity,
			RemainingQuantity: quantity,
			AgentID:           &agentID,
			Status:            "active",
		}
		if action.OrderType == "limit" {
			price := action.Price
			entry.Price = &price
		}
		_, trades, err := s.engine.SubmitOrder(entry)
		s.trades += len(trades)
		// Agents decide without knowing what each of their orders will use up, so
		// some of them are refused. That is part of the simulation.
		if err != nil && !errors.Is(err, orderbook.ErrCannotAfford) {
			log.Printf("WARN: agent %d: %s %s of %d units of listing %d: %v", agentID, action.OrderType, action.Direction, quantity, action.ListingID, err)
		}
	}
}

// closeDayTraders lets all day traders sell what they hold in the listings whose
// trading day ends soon.
func (s *SimulationLoop) closeDayTraders(agents []model.SimAgent, m *market, speed float64) {
	trader, ok := s.agents["day_trader"].(*DayTraderAgent)
	closing := false
	for _, snapshot := range m.snapshots {
		closing = closing || snapshot.Closing
	}
	if !ok || !closing {
		return
	}
	for _, agent := range agents {
		if agent.Archetype != "day_trader" {
			continue
		}
		view, err := s.view(agent.ID, m, speed)
		if err != nil {
			log.Printf("WARN: sim tick: agent %d: %v", agent.ID, err)
			continue
		}
		s.execute(agent.ID, trader.CloseOut(view), m)
	}
}

// repostQuotes lets the market makers whose orders were filled since the last
// tick, by agents or by clients, put new ones into the book.
func (s *SimulationLoop) repostQuotes(m *market, speed float64) {
	var lastID uint64
	if err := s.db.Model(&model.Trade{}).Select("COALESCE(MAX(id), 0)").Scan(&lastID).Error; err != nil {
		log.Printf("WARN: repost quotes: %v", err)
		return
	}
	from := s.repostedUntil
	s.repostedUntil = lastID
	if lastID == from {
		return
	}
	var filled []struct{ AgentID, ListingID uint64 }
	if err := s.db.Table("trades").Select("DISTINCT order_book_entries.agent_id, trades.listing_id").
		Joins("JOIN order_book_entries ON order_book_entries.id IN (trades.buy_entry_id, trades.sell_entry_id)").
		Joins("JOIN sim_agents ON sim_agents.id = order_book_entries.agent_id").
		Where("trades.id > ? AND trades.id <= ? AND sim_agents.archetype = 'market_maker'", from, lastID).
		Find(&filled).Error; err != nil {
		log.Printf("WARN: repost quotes: %v", err)
		return
	}
	listings := make(map[uint64]map[uint64]bool)
	for _, f := range filled {
		if listings[f.AgentID] == nil {
			listings[f.AgentID] = make(map[uint64]bool)
		}
		listings[f.AgentID][f.ListingID] = true
	}
	maker := s.agents["market_maker"]
	for _, id := range sortedIDs(listings) {
		view, err := s.view(id, m, speed)
		if err != nil {
			log.Printf("WARN: repost quotes: agent %d: %v", id, err)
			continue
		}
		view.Repost = true
		view.Holdings = slices.DeleteFunc(view.Holdings, func(h model.SimAgentHolding) bool { return !listings[id][h.ListingID] })
		s.execute(id, maker.Decide(view), m)
	}
}

// refreshPrices sets the price of every listing whose book has changed. An
// option that nobody quotes and that was never traded costs what it is worth.
func (s *SimulationLoop) refreshPrices(m *market) {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: refresh prices: load listings: %v", err)
		return
	}
	best, err := s.obRepo.BestPrices()
	if err != nil {
		log.Printf("WARN: refresh prices: load best prices: %v", err)
		return
	}
	var changed []model.Listing
	for i := range listings {
		l := &listings[i]
		quotes := best[l.ID]
		price := orderbook.MiddlePrice(l, quotes.Bid, quotes.Ask)
		if l.SecurityType == "option" && l.LastTradePrice.IsZero() && (quotes.Bid.IsZero() || quotes.Ask.IsZero()) {
			if premium := s.securities.Options[l.SecurityID].Premium; premium.IsPositive() {
				price = premium
			}
		}
		if !price.Equal(l.Price) {
			l.Price = price
			changed = append(changed, *l)
		}
	}
	if err := s.engine.SetPrices(changed); err != nil {
		log.Printf("WARN: refresh prices: %v", err)
	}
	m.listings = listings
}

func stockPrices(listings []model.Listing) map[uint64]float64 {
	sums, counts := make(map[uint64]float64), make(map[uint64]float64)
	for _, l := range listings {
		if l.SecurityType == "stock" {
			sums[l.SecurityID] += l.Price.InexactFloat64()
			counts[l.SecurityID]++
		}
	}
	for id := range sums {
		sums[id] /= counts[id]
	}
	return sums
}

func (s *SimulationLoop) triggerStops() {
	withStops, err := s.obRepo.ListingsWithStops()
	if err != nil {
		log.Printf("WARN: sim tick: load stop orders: %v", err)
		return
	}
	for _, listingID := range withStops {
		trades, err := s.engine.CheckAndTriggerStops(listingID)
		if err != nil {
			log.Printf("WARN: sim tick: stop orders of listing %d: %v", listingID, err)
		}
		s.trades += len(trades)
	}
}

// recordPrices adds the current price of every listing to the ticks the agents
// analyse and to the price history.
func (s *SimulationLoop) recordPrices(now time.Time) {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		log.Printf("WARN: record prices: load listings: %v", err)
		return
	}
	for _, listing := range listings {
		ticks, price := s.priceTicks[listing.ID], listing.Price
		if n := len(ticks); n > 0 && ticks[n-1].Equal(price) {
			price = ticks[n-1] // shares its digits; most prices stay the same
		}
		ticks = append(ticks, price)
		if len(ticks) > maxPriceTicks {
			ticks = ticks[len(ticks)-maxPriceTicks:]
		}
		s.priceTicks[listing.ID] = ticks
	}
	points, err := s.pricePoints(listings, now)
	if err != nil {
		log.Printf("WARN: record prices: %v", err)
		return
	}
	s.priceWriter.Write(points)
}

// patience is how much longer institutions wait for their orders to be filled.
// They place them further away from the market than others.
const patience = 12

// cleanupStaleAgentOrders cancels agent orders older than ttl and unlocks their reserved funds.
func (s *SimulationLoop) cleanupStaleAgentOrders(ttl time.Duration) {
	var stale []model.OrderBookEntry
	now := time.Now()
	patient := s.db.Model(&model.SimAgent{}).Select("id").Where("archetype = 'institutional'")
	if err := s.db.Select("id", "listing_id").
		Where("agent_id IS NOT NULL AND status = 'active' AND created_at < ?", now.Add(-ttl)).
		Where("created_at < ? OR agent_id NOT IN (?)", now.Add(-patience*ttl), patient).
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
