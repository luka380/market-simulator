package external

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
)

// errUnknown means that a message belongs to nothing that this service has
// agreed to, or that its sender did not prove who it is.
var errUnknown = errors.New("no trade or order belongs to this message")

// sender identifies the exchange that a message comes from: by the token in the
// address that it called, or by the key of the connection that we opened.
type sender struct{ token, key string }

// from selects the rows of a table that belong to the sender.
func (s sender) from(tx *gorm.DB) *gorm.DB {
	if s.token != "" {
		return tx.Where("token = ?", s.token)
	}
	return tx.Where("exchange_id IN (?)", tx.Session(&gorm.Session{NewDB: true}).Model(&model.ExternalExchange{}).Select("id").Where("protocol_key = ?", s.key))
}

// numbered selects the order with the exchange's number. With a token it is
// known even before the exchange has answered and told us the number.
func numbered(from sender) string {
	if from.token != "" {
		return "(remote_id = ? OR remote_id IS NULL)"
	}
	return "remote_id = ?"
}

// message is what ReceiveStockRequest and ReceivePaymentRequest have in common.
type message struct {
	protocol.SettlementReference
	kind      string // MessageDelivery, MessagePayment or MessageReversal
	direction string // of the trade: stock belongs to a purchase, money to a sale
	ticker    string // the next three only for stock
	quantity  int64
	price     decimal.Decimal
	total     decimal.Decimal
}

func stockMessage(r *protocol.ReceiveStockRequest) message {
	return message{r.SettlementReference, r.Type, "buy", r.Ticker, r.Quantity, r.Price, r.TotalCost}
}

func paymentMessage(r *protocol.ReceivePaymentRequest) message {
	return message{SettlementReference: r.SettlementReference, kind: r.Type, direction: "sell", total: r.Amount}
}

// receive books what an exchange has sent, or takes it back. The agent's part
// follows in the background. The same message can arrive twice.
func (t *Trader) receive(from sender, m message) error {
	var trade *model.ExternalTrade
	err := t.db.Transaction(func(tx *gorm.DB) (err error) {
		if trade, err = t.tradeOf(tx, from, m); err != nil || trade == nil {
			return err
		}
		if m.kind == protocol.MessageReversal {
			if trade.Status == model.ExternalTradeSettled {
				return fmt.Errorf("trade %d is complete and cannot be reversed", trade.ID)
			}
			return nil
		}
		if trade.Status == model.ExternalTradeFailed {
			return fmt.Errorf("trade %d has failed", trade.ID)
		}
		if trade.Direction != m.direction || !trade.TotalCost.Equal(m.total) || (m.direction == "buy" && (trade.Ticker != m.ticker || trade.Quantity != m.quantity)) {
			return fmt.Errorf("this is not what was agreed for trade %d", trade.ID)
		}
		if trade.Received {
			return nil
		}
		changes := map[string]any{"received": true}
		if trade.Status == model.ExternalTradeReserved {
			changes["status"] = model.ExternalTradeAgreed // faster than the answer to our confirmation
		}
		return tx.Model(trade).Updates(changes).Error
	})
	if err != nil || trade == nil {
		return err
	}
	if m.kind == protocol.MessageReversal {
		return t.end(trade, false)
	}
	go t.advanceTrade(trade.ID)
	return nil
}

// tradeOf returns the trade that a message is about. The first message about a
// fill creates it. A reversal of something that was never booked has none.
func (t *Trader) tradeOf(tx *gorm.DB, from sender, m message) (*model.ExternalTrade, error) {
	locked := func() *gorm.DB { return from.from(tx.Clauses(clause.Locking{Strength: "UPDATE"})) }
	var trade model.ExternalTrade
	if m.ReservationID != nil {
		err := locked().Where("reservation_id = ?", *m.ReservationID).Order("id DESC").First(&trade).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errUnknown
		}
		return &trade, err
	}
	if m.OrderID == nil {
		return nil, errUnknown
	}
	var order model.ExternalOrder
	err := locked().Where(numbered(from), *m.OrderID).Order("id DESC").First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errUnknown
	}
	if err != nil {
		return nil, err
	}

	known := tx.Where("order_id = ?", order.ID)
	if m.SettlementID != nil {
		known = known.Where("settlement_id = ?", *m.SettlementID)
	} else {
		known = known.Where("settlement_id IS NULL AND total_cost = ? AND status NOT IN ?", m.total, ended)
	}
	err = known.Order("id DESC").First(&trade).Error
	if err == nil && (m.SettlementID != nil || m.kind == protocol.MessageReversal) {
		return &trade, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if m.kind == protocol.MessageReversal {
		return nil, nil
	}
	return t.newFill(tx, &order, m)
}

// newFill books the first message about a fill of an order.
func (t *Trader) newFill(tx *gorm.DB, order *model.ExternalOrder, m message) (*model.ExternalTrade, error) {
	if order.Status != model.ExternalOrderOpen {
		return nil, errors.New("the order has ended")
	}
	if order.Direction != m.direction || !m.total.IsPositive() {
		return nil, errors.New("this does not fit the order")
	}
	if m.direction == "buy" { // what a payment is for is checked by learnQuantity
		open, err := t.openUnits(tx, order)
		if err != nil {
			return nil, err
		}
		if m.ticker != order.Ticker || m.quantity <= 0 || m.quantity > open || m.price.GreaterThan(order.Price) ||
			!m.total.Equal(m.price.Mul(decimal.NewFromInt(m.quantity))) {
			return nil, errors.New("this does not fit the order")
		}
	}
	if order.RemoteID == nil {
		if err := tx.Model(order).Update("remote_id", *m.OrderID).Error; err != nil {
			return nil, err
		}
	}
	trade := &model.ExternalTrade{
		AgentID: order.AgentID, ExchangeID: order.ExchangeID, Token: order.Token, OrderID: &order.ID, SettlementID: m.SettlementID,
		Ticker: order.Ticker, Direction: order.Direction, Quantity: m.quantity, Price: m.price, TotalCost: m.total,
		Received: true, Status: model.ExternalTradeAgreed, NextTryAt: time.Now().UTC(),
	}
	return trade, tx.Create(trade).Error
}

// orderChanged looks at an order again because its exchange reported something.
func (t *Trader) orderChanged(from sender, remoteID uint64) error {
	var order model.ExternalOrder
	err := from.from(t.db).Where(numbered(from), remoteID).Order("id DESC").First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errUnknown
	}
	if err == nil {
		go t.advanceOrder(order.ID)
	}
	return err
}

// onEvent handles an event from a WebSocket connection that we opened with key.
// It must not wait for answers, because they arrive through its goroutine.
func (t *Trader) onEvent(key, event string, data json.RawMessage) {
	switch event {
	case "receive_stock":
		var stock protocol.ReceiveStockRequest
		if err := json.Unmarshal(data, &stock); err != nil {
			log.Printf("WARN: external exchange: %s: %v", event, err)
			return
		}
		go t.onMessage(key, stockMessage(&stock), func(remote exchange) error { return remote.DeliverStock(stock) })
	case "receive_payment":
		var payment protocol.ReceivePaymentRequest
		if err := json.Unmarshal(data, &payment); err != nil {
			log.Printf("WARN: external exchange: %s: %v", event, err)
			return
		}
		go t.onMessage(key, paymentMessage(&payment), func(remote exchange) error { return remote.SendPayment(payment) })
	case "order_status":
		var order struct {
			OrderID uint64 `json:"order_id"`
		}
		if err := json.Unmarshal(data, &order); err != nil {
			log.Printf("WARN: external exchange: %s: %v", event, err)
			return
		}
		if err := t.orderChanged(sender{key: key}, order.OrderID); err != nil && !errors.Is(err, errUnknown) {
			log.Printf("WARN: external exchange: %s: %v", event, err)
		}
	}
}

// onMessage receives stock or money over a WebSocket. A reversal is repeated by
// the exchange until accept has been called.
func (t *Trader) onMessage(key string, m message, accept func(exchange) error) {
	err := t.receive(sender{key: key}, m)
	for range 10 {
		if !errors.Is(err, errUnknown) || m.OrderID == nil {
			break
		}
		// The first fill can be faster than the answer that numbers our order.
		time.Sleep(200 * time.Millisecond)
		err = t.receive(sender{key: key}, m)
	}
	if err == nil && m.kind == protocol.MessageReversal {
		err = t.answer(key, accept)
	}
	// Others with the same key see each other's messages.
	if err != nil && !errors.Is(err, errUnknown) {
		log.Printf("WARN: external exchange: %v", err)
	}
}

// answer calls the exchange that uses a key.
func (t *Trader) answer(key string, call func(exchange) error) error {
	var ext model.ExternalExchange
	if err := t.db.Where("protocol_key = ? AND web_socket_url IS NOT NULL", key).First(&ext).Error; err != nil {
		return err
	}
	return call(t.connect(&ext))
}

// Handler receives the calls of external exchanges. The addresses contain a
// secret token that only the exchange of the trade or order was told.
type Handler struct{ trader *Trader }

func NewHandler(trader *Trader) *Handler { return &Handler{trader} }

// ReceiveStock handles POST /protocol/:token/receive-stock
func (h *Handler) ReceiveStock(c *gin.Context) {
	var req protocol.ReceiveStockRequest
	h.handle(c, &req, func() message { return stockMessage(&req) }, protocol.MessageDelivery)
}

// ReceivePayment handles POST /protocol/:token/receive-payment
func (h *Handler) ReceivePayment(c *gin.Context) {
	var req protocol.ReceivePaymentRequest
	h.handle(c, &req, func() message { return paymentMessage(&req) }, protocol.MessagePayment)
}

func (h *Handler) handle(c *gin.Context, req any, read func() message, normal string) {
	if err := c.ShouldBindJSON(req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	m := read()
	if m.kind != normal && m.kind != protocol.MessageReversal {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", fmt.Sprintf("type must be '%s' or 'reversal'", normal))
		return
	}
	h.respond(c, h.trader.receive(sender{token: c.Param("token")}, m))
}

// WebhookOrderFill handles POST /protocol/:token/webhook/order-fill
func (h *Handler) WebhookOrderFill(c *gin.Context) {
	var fill protocol.OrderFillWebhook
	if err := c.ShouldBindJSON(&fill); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	h.respond(c, h.trader.orderChanged(sender{token: c.Param("token")}, fill.OrderID))
}

func (h *Handler) respond(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errUnknown):
		middleware.ApiError(c, http.StatusNotFound, "not_found", err.Error())
	case err != nil:
		middleware.ApiError(c, http.StatusConflict, "rejected", err.Error())
	default:
		middleware.ApiSuccess(c, protocol.SettlementResponse{Status: "accepted"})
	}
}
