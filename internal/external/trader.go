// Package external lets simulated agents trade on exchanges of other systems,
// for example of banks or of another simulator. There this service is the client
// of the protocol that it offers to others itself.
//
// Market orders become reservations and limit orders wait on the other exchange.
// Whatever the agent needs for them stays locked until both sides have done
// their part, so neither cash nor units can be lost if something fails.
package external

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	mathrand "math/rand"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/simulation"
)

const (
	// share of the agents that look at an external exchange in one tick.
	share = 0.05
	// maxOrders is how many new orders an agent may place in one visit.
	maxOrders = 3
	// maxPriceTicks is how many recent prices the agents can look back on.
	maxPriceTicks = 50
	// reconnectAfter is how long REST is used after a WebSocket connection failed.
	reconnectAfter = time.Minute
	// checkEvery is how often Start looks for trades and orders that wait.
	checkEvery = 5 * time.Second
)

// slippage is how much worse than the listed price a reservation may be.
var slippage = decimal.RequireFromString("0.05")

// exchange is the protocol as a client uses it, over REST or a WebSocket.
type exchange interface {
	ListStocks() ([]protocol.ProtocolStock, error)
	Reserve(ticker, direction string, quantity int64) (*protocol.ReserveResponse, error)
	GetReservation(id uint64) (*protocol.ReservationResponse, error)
	Confirm(id uint64, callbackURL string) error
	Cancel(id uint64) error
	PlaceOrder(protocol.OrderRequest) (*protocol.OrderResponse, error)
	PollOrder(id uint64) (*protocol.OrderResponse, error)
	FindOrder(reference string) (*protocol.OrderResponse, error)
	CancelOrder(id uint64) error
	SendPayment(protocol.ReceivePaymentRequest) error
	DeliverStock(protocol.ReceiveStockRequest) error
}

var _, _ exchange = (*protocol.Client)(nil), (*protocol.WSClient)(nil)

// Options are the parts of a Trader that main or a test chooses.
type Options struct {
	HTTPClient *http.Client      // from protocol.NewHTTPClient
	Dialer     *websocket.Dialer // from protocol.NewWSDialer
	SelfURL    string            // where the other exchanges reach this service
	OrderTTL   time.Duration     // when unfilled orders are cancelled
	Agents     map[string]simulation.Agent
	Rng        *mathrand.Rand // used by one goroutine at a time
}

// Trader sends agents to external exchanges.
type Trader struct {
	Options
	db        *gorm.DB
	agentRepo *repository.AgentRepository
	settings  *repository.SystemSettingRepository
	exchanges *repository.ExternalExchangeRepository

	visiting atomic.Bool                             // guards the next field and Rng
	prices   map[uint64]map[string][]decimal.Decimal // by exchange and ticker

	busy sync.Map // name of a trade or order → *sync.Mutex

	mu          sync.Mutex             // guards the map, not what is in it
	connections map[uint64]*connection // by exchange
}

// connection is the WebSocket to an exchange.
type connection struct {
	mu      sync.Mutex
	client  *protocol.WSClient // nil if the last attempt failed
	retryAt time.Time
}

func (c *connection) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		c.client.Close()
	}
}

func NewTrader(db *gorm.DB, options Options) *Trader {
	return &Trader{
		Options: options, db: db, agentRepo: repository.NewAgentRepository(db),
		settings: repository.NewSystemSettingRepository(db), exchanges: repository.NewExternalExchangeRepository(db),
		prices: make(map[uint64]map[string][]decimal.Decimal), connections: make(map[uint64]*connection),
	}
}

// Start completes trades and looks after waiting orders until ctx ends. It also
// takes up what was left open when the service stopped.
func (t *Trader) Start(ctx context.Context) {
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := t.Advance(); err != nil {
				log.Printf("WARN: external trading: %v", err)
			}
		case <-ctx.Done():
			t.mu.Lock()
			defer t.mu.Unlock()
			for _, c := range t.connections {
				c.close()
			}
			return
		}
	}
}

// Visit lets some of the agents look at external exchanges. It returns at once:
// a slow exchange must not hold up the market. While the previous agents are
// still away, it does nothing.
func (t *Trader) Visit(agents []model.SimAgent, speed float64) {
	if buy, sell := t.enabled(); !buy && !sell || len(agents) == 0 {
		return
	}
	go func() {
		if err := t.VisitNow(agents, max(1, int(float64(len(agents))*share)), speed); err != nil {
			log.Printf("WARN: external trading: %v", err)
		}
	}()
}

// enabled reads the switches of the admin API.
func (t *Trader) enabled() (buy, sell bool) {
	on := func(key string) bool {
		value, err := t.settings.Get(key)
		return err == nil && value == "true"
	}
	return on(model.SettingExternalBuy), on(model.SettingExternalSell)
}

// VisitNow sends the given number of agents to random exchanges and waits until
// they have placed their orders.
func (t *Trader) VisitNow(agents []model.SimAgent, count int, speed float64) error {
	if !t.visiting.CompareAndSwap(false, true) {
		return nil
	}
	defer t.visiting.Store(false)
	buy, sell := t.enabled()
	active, err := t.exchanges.ListActive()
	if err != nil || len(active) == 0 || (!buy && !sell) {
		return err
	}
	places := make(map[uint64]*place)
	for _, i := range t.Rng.Perm(len(agents))[:min(count, len(agents))] {
		ext := &active[t.Rng.Intn(len(active))]
		p, known := places[ext.ID]
		if !known {
			if p, err = t.look(ext); err != nil {
				log.Printf("WARN: external exchange %d (%s): %v", ext.ID, ext.Name, err)
			}
			places[ext.ID] = p // nil if it cannot be reached
		}
		if p == nil {
			continue
		}
		p.buy, p.sell = buy, sell
		if err := t.act(&agents[i], p, speed); err != nil {
			log.Printf("WARN: agent %d on external exchange %d: %v", agents[i].ID, ext.ID, err)
		}
	}
	return nil
}

// place is an external exchange as the agents see it. They expect listings with
// numbers, so every ticker gets one for the time of a visit.
type place struct {
	exchange
	id        uint64
	buy, sell bool // what the agents may do
	tickers   map[uint64]string
	numbers   map[string]uint64
	market    map[uint64]simulation.ListingSnapshot
}

// look loads what an exchange offers.
func (t *Trader) look(ext *model.ExternalExchange) (*place, error) {
	remote := t.connect(ext)
	stocks, err := remote.ListStocks()
	if err != nil {
		return nil, err
	}
	history := t.prices[ext.ID]
	if history == nil {
		history = make(map[string][]decimal.Decimal)
		t.prices[ext.ID] = history
	}
	p := &place{exchange: remote, id: ext.ID, tickers: make(map[uint64]string), numbers: make(map[string]uint64),
		market: make(map[uint64]simulation.ListingSnapshot)}
	for i, stock := range stocks {
		if !stock.Price.IsPositive() || stock.Ticker == "" {
			continue
		}
		ticks := history[stock.Ticker]
		if len(ticks) == 0 { // agents that look back need something to look at
			ticks = slices.Repeat([]decimal.Decimal{stock.Price}, 10)
		}
		ticks = append(ticks, stock.Price)
		ticks = slices.Clone(ticks[max(0, len(ticks)-maxPriceTicks):])
		history[stock.Ticker] = ticks
		number := uint64(i + 1)
		p.tickers[number], p.numbers[stock.Ticker] = stock.Ticker, number
		p.market[number] = simulation.ListingSnapshot{
			ListingID: number, SecurityType: "stock", LastPrice: stock.Price, Volume: stock.Volume, PriceTicks: ticks,
		}
	}
	return p, nil
}

// act lets one agent decide and carries out its decisions.
func (t *Trader) act(agent *model.SimAgent, p *place, speed float64) error {
	strategy, ok := t.Agents[agent.Archetype]
	if !ok {
		return nil
	}
	current, err := t.agentRepo.GetByID(agent.ID)
	if err != nil {
		return err
	}
	view := simulation.View{Agent: current, Market: p.market, Speed: speed}
	var holdings []model.ExternalHolding
	if err := t.db.Where("agent_id = ? AND exchange_id = ?", agent.ID, p.id).Order("id").Find(&holdings).Error; err != nil {
		return err
	}
	for _, h := range holdings {
		if number, ok := p.numbers[h.Ticker]; ok {
			view.Holdings = append(view.Holdings, model.SimAgentHolding{
				AgentID: agent.ID, ListingID: number, Quantity: h.Quantity, LockedQuantity: h.LockedQuantity, AvgBuyPrice: h.AvgBuyPrice,
			})
		}
	}
	var orders []model.ExternalOrder
	if err := t.db.Where("agent_id = ? AND exchange_id = ? AND status = ? AND expires_at > ?", agent.ID, p.id, model.ExternalOrderOpen, time.Now().UTC()).
		Order("id").Find(&orders).Error; err != nil {
		return err
	}
	for _, o := range orders {
		side := "bid"
		if o.Direction == "sell" {
			side = "ask"
		}
		view.Orders = append(view.Orders, model.OrderBookEntry{
			ID: o.ID, ListingID: p.numbers[o.Ticker], Direction: side, OrderType: "limit", Price: &o.Price,
			Quantity: o.Quantity, RemainingQuantity: o.Quantity - o.Settled, AgentID: &agent.ID, Status: "active",
		})
	}

	placed := 0
	for _, action := range strategy.Decide(view) {
		if action.Cancel != 0 {
			if err := t.giveUp(agent.ID, action.Cancel); err != nil {
				return err
			}
			continue
		}
		direction, allowed := "buy", p.buy
		if action.Direction == "ask" {
			direction, allowed = "sell", p.sell
		}
		if !allowed || placed == maxOrders || action.Quantity <= 0 {
			continue
		}
		placed++
		ticker := p.tickers[action.ListingID]
		if action.OrderType == "market" {
			err = t.reserve(agent.ID, p, ticker, direction, action.Quantity, p.market[action.ListingID].LastPrice)
		} else {
			err = t.placeOrder(agent.ID, p, ticker, direction, action.Quantity, action.Price.Round(8))
		}
		// Agents decide without knowing what each order will use up, and the market
		// moves meanwhile. That some orders are refused is part of the simulation.
		if err != nil && !errors.Is(err, errCannotAfford) && !protocol.Refused(err) {
			return err
		}
	}
	return nil
}

// giveUp makes an order expire, which cancels it.
func (t *Trader) giveUp(agentID, orderID uint64) error {
	now := time.Now().UTC()
	return t.db.Model(&model.ExternalOrder{}).Where("id = ? AND agent_id = ? AND status = ?", orderID, agentID, model.ExternalOrderOpen).
		Updates(map[string]any{"expires_at": now, "next_try_at": now}).Error
}

// reserve trades at the current prices.
func (t *Trader) reserve(agentID uint64, p *place, ticker, direction string, quantity int64, price decimal.Decimal) error {
	res, err := p.Reserve(ticker, direction, quantity)
	if err != nil {
		return err
	}
	expected := price.Mul(decimal.NewFromInt(quantity))
	fair := res.TotalCost.LessThanOrEqual(expected.Mul(decimal.NewFromInt(1).Add(slippage)))
	if direction == "sell" {
		fair = res.TotalCost.GreaterThanOrEqual(expected.Mul(decimal.NewFromInt(1).Sub(slippage)))
	}
	if res.Quantity != quantity || !res.TotalCost.IsPositive() || !fair {
		return errors.Join(fmt.Errorf("%d %s at %s: not what the agent wanted", res.Quantity, ticker, res.TotalCost), p.Cancel(res.ReservationID))
	}
	trade := &model.ExternalTrade{
		AgentID: agentID, ExchangeID: p.id, Token: newToken(), ReservationID: &res.ReservationID, Ticker: ticker, Direction: direction,
		Quantity: quantity, Price: res.TotalCost.DivRound(decimal.NewFromInt(quantity), 8), TotalCost: res.TotalCost,
		Status: model.ExternalTradeReserved, NextTryAt: time.Now().UTC(),
	}
	err = t.db.Transaction(func(tx *gorm.DB) error {
		if err := t.lock(tx, agentID, p.id, ticker, direction, quantity, res.TotalCost); err != nil {
			return err
		}
		return tx.Create(trade).Error
	})
	if err != nil {
		return errors.Join(err, p.Cancel(res.ReservationID))
	}
	t.advanceTrade(trade.ID)
	return nil
}

// placeOrder leaves an order at the other exchange.
func (t *Trader) placeOrder(agentID uint64, p *place, ticker, direction string, quantity int64, price decimal.Decimal) error {
	if !price.IsPositive() {
		return nil
	}
	now := time.Now().UTC()
	order := &model.ExternalOrder{
		AgentID: agentID, ExchangeID: p.id, Token: newToken(), Ticker: ticker, Direction: direction, Price: price, Quantity: quantity,
		Status: model.ExternalOrderOpen, ExpiresAt: now.Add(t.OrderTTL), NextTryAt: now.Add(orderCheck),
	}
	if err := t.db.Transaction(func(tx *gorm.DB) error {
		if err := t.lock(tx, agentID, p.id, ticker, direction, quantity, price.Mul(decimal.NewFromInt(quantity))); err != nil {
			return err
		}
		return tx.Create(order).Error
	}); err != nil {
		return err
	}
	// The first fill can arrive before this answer and brings the number too.
	answer, err := p.PlaceOrder(protocol.OrderRequest{
		Ticker: ticker, Direction: direction, OrderType: "limit", Quantity: quantity, LimitValue: &price, CallbackURL: t.callbackURL(order.Token),
		ClientReference: order.Token,
	})
	if err == nil {
		return t.db.Model(order).Where("remote_id IS NULL").Update("remote_id", answer.OrderID).Error
	}
	if protocol.Refused(err) {
		return errors.Join(err, t.closeOrder(order.ID))
	}
	return err // it may exist; advanceOrder looks for it
}

// connect returns the way to an exchange: its WebSocket if it has one that
// works, and REST otherwise.
func (t *Trader) connect(ext *model.ExternalExchange) exchange {
	rest := protocol.NewClient(t.HTTPClient, ext.BaseURL, ext.ProtocolKey)
	if ext.WebSocketURL == nil {
		return rest
	}
	t.mu.Lock()
	c := t.connections[ext.ID]
	if c == nil {
		c = new(connection)
		t.connections[ext.ID] = c
	}
	t.mu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && !c.client.Closed() {
		return c.client
	}
	if time.Now().Before(c.retryAt) {
		return rest
	}
	key := ext.ProtocolKey
	client, err := protocol.NewWSClient(t.Dialer, *ext.WebSocketURL, key, func(event string, data json.RawMessage) {
		t.onEvent(key, event, data)
	})
	c.client, c.retryAt = client, time.Now().Add(reconnectAfter)
	if err != nil {
		log.Printf("WARN: external exchange %d: no WebSocket, using REST: %v", ext.ID, err)
		return rest
	}
	return client
}

// newToken returns the secret part of a callback address.
func newToken() string { return rand.Text() + rand.Text() }

func (t *Trader) callbackURL(token string) string {
	return strings.TrimRight(t.SelfURL, "/") + "/protocol/" + token
}
