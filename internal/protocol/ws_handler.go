package protocol

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	// A page of any origin may connect. It gains nothing by that: the key comes
	// with the first message, never from a cookie that the browser would add.
	CheckOrigin: func(r *http.Request) bool { return true },
}

// authTimeout is how long a new connection may stay unauthenticated.
const authTimeout = 10 * time.Second

// maxMessageSize is the largest message a client may send, in bytes.
const maxMessageSize = 64 << 10

// Price levels per side in the answer to an order book request.
const (
	defaultOrderBookDepth = 20
	maxOrderBookDepth     = 100
)

// WSRequest is a JSON-RPC style request from the client.
type WSRequest struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// WSResponse is a JSON-RPC style response to the client.
type WSResponse struct {
	ID     uint64      `json:"id"`
	Result interface{} `json:"result,omitempty"`
	Error  *WSError    `json:"error,omitempty"`
}

// WSError is the error object in a response.
type WSError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WSHandler upgrades HTTP connections to WebSocket and dispatches messages.
type WSHandler struct {
	manager  *WSManager
	bankRepo *repository.BankRepository
	provider *ProviderHandler
}

// NewWSHandler creates a new WebSocket handler.
func NewWSHandler(manager *WSManager, bankRepo *repository.BankRepository, provider *ProviderHandler) *WSHandler {
	return &WSHandler{
		manager:  manager,
		bankRepo: bankRepo,
		provider: provider,
	}
}

// HandleUpgrade is the Gin handler for the WebSocket endpoint.
// GET /exchanges/:exchange_id/protocol/ws
func (h *WSHandler) HandleUpgrade(c *gin.Context) {
	exchangeIDStr := c.Param("exchange_id")
	exchangeID, err := strconv.ParseUint(exchangeIDStr, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange_id")
		return
	}

	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("WARN: ws upgrade failed: %v", err)
		return
	}

	wsConn := NewWSConnection(conn, exchangeID)

	// Start write pump in background
	go wsConn.WritePump()

	// Read pump runs in this goroutine
	h.readPump(wsConn)
}

// readPump reads messages from the WebSocket and dispatches them.
func (h *WSHandler) readPump(wsConn *WSConnection) {
	defer func() {
		h.manager.Unregister(wsConn)
		wsConn.Close()
	}()

	wsConn.conn.SetReadLimit(maxMessageSize)
	_ = wsConn.conn.SetReadDeadline(time.Now().Add(authTimeout))
	for {
		_, message, err := wsConn.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("WARN: ws read error: %v", err)
			}
			return
		}

		if wsConn.isClosed() {
			return // refused, whatever else it sends
		}
		var req WSRequest
		if err := json.Unmarshal(message, &req); err != nil {
			h.sendError(wsConn, 0, "parse_error", "invalid JSON message")
			continue
		}

		// Authentication gate
		if !wsConn.authenticated && req.Method != "authenticate" {
			h.sendError(wsConn, req.ID, "unauthorized", "must authenticate first")
			continue
		}

		if err := middleware.CheckJSON(message); err != nil {
			h.sendError(wsConn, req.ID, "validation_error", err.Error())
			continue
		}
		h.dispatch(wsConn, &req)
	}
}

// dispatch routes a request to the appropriate handler method.
func (h *WSHandler) dispatch(wsConn *WSConnection, req *WSRequest) {
	switch req.Method {
	case "authenticate":
		h.handleAuthenticate(wsConn, req)
	case "subscribe":
		h.handleSubscribe(wsConn, req)
	case "unsubscribe":
		h.handleUnsubscribe(wsConn, req)
	case "list_stocks":
		h.handleListStocks(wsConn, req)
	case "get_stock":
		h.handleGetStock(wsConn, req)
	case "list_listings":
		h.handleListListings(wsConn, req)
	case "get_orderbook":
		h.handleGetOrderbook(wsConn, req)
	case "get_history":
		h.handleGetHistory(wsConn, req)
	case "reserve":
		h.handleReserve(wsConn, req)
	case "get_reservation":
		h.handleGetReservation(wsConn, req)
	case "confirm_reservation":
		h.handleConfirmReservation(wsConn, req)
	case "cancel_reservation":
		h.handleCancelReservation(wsConn, req)
	case "place_order":
		h.handlePlaceOrder(wsConn, req)
	case "list_orders":
		h.handleListOrders(wsConn, req)
	case "get_order":
		h.handleGetOrder(wsConn, req)
	case "cancel_order":
		h.handleCancelOrder(wsConn, req)
	case "receive_stock":
		h.handleReceiveStock(wsConn, req)
	case "receive_payment":
		h.handleReceivePayment(wsConn, req)
	default:
		h.sendError(wsConn, req.ID, "unknown_method", "method not recognized: "+req.Method)
	}
}

// --- Authentication ---

func (h *WSHandler) handleAuthenticate(wsConn *WSConnection, req *WSRequest) {
	if wsConn.authenticated {
		h.sendError(wsConn, req.ID, "validation_error", "already authenticated")
		return
	}
	var params struct {
		ProtocolKey string `json:"protocol_key"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ProtocolKey == "" {
		h.sendError(wsConn, req.ID, "validation_error", "protocol_key required")
		return
	}

	bank, err := h.bankRepo.FindByAPIKey(params.ProtocolKey)
	if err != nil {
		h.sendError(wsConn, req.ID, "unauthorized", "invalid protocol key")
		wsConn.Close() // after the answer has been sent
		return
	}

	wsConn.bankID = bank.ID
	wsConn.authenticated = true
	_ = wsConn.conn.SetReadDeadline(time.Time{})
	h.manager.Register(wsConn)

	h.sendResult(wsConn, req.ID, map[string]interface{}{
		"status":  "authenticated",
		"bank_id": bank.ID,
	})
}

// --- Subscriptions ---

// channels are the events that a client can subscribe to. It gets the others,
// which concern only itself, without asking.
var channels = []string{"price_update", "trade", "orderbook_update"}

type subscription struct {
	Channels []string `json:"channels"`
	Tickers  []string `json:"tickers"`
}

// subscriptionIn reads the parameters of subscribe and unsubscribe. It answers
// with an error and returns false if they make no sense.
func (h *WSHandler) subscriptionIn(wsConn *WSConnection, req *WSRequest) (params subscription, ok bool) {
	problem := ""
	if err := json.Unmarshal(req.Params, &params); err != nil {
		problem = "invalid params"
	} else if len(params.Channels) == 0 || len(params.Tickers) == 0 {
		problem = "channels and tickers are required"
	} else if slices.ContainsFunc(params.Channels, func(name string) bool { return !slices.Contains(channels, name) }) {
		problem = "channels must be " + strings.Join(channels, ", ")
	}
	if problem != "" {
		h.sendError(wsConn, req.ID, "validation_error", problem)
	}
	return params, problem == ""
}

func (h *WSHandler) handleSubscribe(wsConn *WSConnection, req *WSRequest) {
	params, ok := h.subscriptionIn(wsConn, req)
	if !ok {
		return
	}
	tickers, problem := h.provider.tickersOf(wsConn.exchangeID, params.Tickers)
	if problem != nil {
		h.send(wsConn, req.ID, nil, problem)
		return
	}
	wsConn.Subscribe(params.Channels, tickers)
	h.sendResult(wsConn, req.ID, gin.H{"subscribed": params.Channels, "tickers": tickers})
}

func (h *WSHandler) handleUnsubscribe(wsConn *WSConnection, req *WSRequest) {
	params, ok := h.subscriptionIn(wsConn, req)
	if !ok {
		return
	}
	// The contract behind a ticker may have expired, so unknown ones are fine.
	tickers, problem := h.provider.tickersOf(wsConn.exchangeID, params.Tickers)
	if problem != nil {
		tickers = params.Tickers
	}
	wsConn.Unsubscribe(params.Channels, tickers)
	h.sendResult(wsConn, req.ID, gin.H{"unsubscribed": params.Channels, "tickers": tickers})
}

// --- Market Data Methods ---

func (h *WSHandler) handleListStocks(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		Sector  string `json:"sector"`
		Page    int    `json:"page"`
		PerPage int    `json:"per_page"`
	}
	if !h.optionalParams(wsConn, req, &params) {
		return
	}

	stocks, err := h.provider.stocksOn(wsConn.exchangeID, params.Sector)
	if err != nil {
		h.sendError(wsConn, req.ID, "internal_error", "failed to fetch stocks")
		return
	}
	if params.Page != 0 || params.PerPage != 0 {
		page, perPage := middleware.ValidPage(params.Page, params.PerPage)
		stocks = pageOf(stocks, page, perPage)
	}

	h.sendResult(wsConn, req.ID, stocks)
}

func (h *WSHandler) handleGetStock(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		Ticker string `json:"ticker"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Ticker == "" {
		h.sendError(wsConn, req.ID, "validation_error", "ticker required")
		return
	}
	stock, problem := h.provider.stockOn(wsConn.exchangeID, params.Ticker)
	h.send(wsConn, req.ID, stock, problem)
}

func (h *WSHandler) handleListListings(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		SecurityType string `json:"security_type"`
	}
	if !h.optionalParams(wsConn, req, &params) {
		return
	}

	result, err := h.provider.listingsOn(wsConn.exchangeID, params.SecurityType)
	if err != nil {
		h.sendError(wsConn, req.ID, "internal_error", "failed to fetch listings")
		return
	}

	h.sendResult(wsConn, req.ID, result)
}

func (h *WSHandler) handleGetOrderbook(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ListingID uint64 `json:"listing_id"`
		Depth     int    `json:"depth"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ListingID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "listing_id required")
		return
	}
	book, problem := h.provider.orderBook(wsConn.exchangeID, params.ListingID, params.Depth)
	h.send(wsConn, req.ID, book, problem)
}

func (h *WSHandler) handleGetHistory(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ListingID uint64 `json:"listing_id"`
		Interval  string `json:"interval"`
		From      string `json:"from"`
		To        string `json:"to"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ListingID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "listing_id required")
		return
	}

	if _, problem := h.provider.listingOn(wsConn.exchangeID, params.ListingID); problem != nil {
		h.send(wsConn, req.ID, nil, problem)
		return
	}

	candles, err := h.provider.historySvc.GetCandles(params.ListingID, params.Interval, params.From, params.To)
	if errors.Is(err, service.ErrInvalidHistoryRequest) {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	if err != nil {
		h.sendError(wsConn, req.ID, "internal_error", "failed to fetch history")
		return
	}

	h.sendResult(wsConn, req.ID, candles)
}

// --- Trading Methods ---

func (h *WSHandler) handleReserve(wsConn *WSConnection, req *WSRequest) {
	var params ReserveRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	reservation, problem := h.provider.reserve(wsConn.bankID, wsConn.exchangeID, params)
	h.send(wsConn, req.ID, reservation, problem)
}

func (h *WSHandler) handleGetReservation(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ReservationID uint64 `json:"reservation_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ReservationID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "reservation_id required")
		return
	}

	reservation, problem := h.provider.reservation(wsConn.bankID, params.ReservationID)
	h.send(wsConn, req.ID, reservation, problem)
}

func (h *WSHandler) handleConfirmReservation(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ReservationID uint64 `json:"reservation_id"`
		CallbackURL   string `json:"callback_url"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ReservationID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "reservation_id required")
		return
	}

	if params.CallbackURL != "" && !IsHTTPURL(params.CallbackURL) {
		h.sendError(wsConn, req.ID, "validation_error", "callback_url must be an http or https address")
		return
	}

	result, problem := h.provider.confirm(wsConn.bankID, params.ReservationID, params.CallbackURL)
	h.send(wsConn, req.ID, result, problem)
}

func (h *WSHandler) handleCancelReservation(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ReservationID uint64 `json:"reservation_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ReservationID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "reservation_id required")
		return
	}

	if err := h.provider.marketSvc.Cancel(wsConn.bankID, params.ReservationID); err != nil {
		h.sendError(wsConn, req.ID, "cancel_failed", err.Error())
		return
	}

	h.sendResult(wsConn, req.ID, map[string]interface{}{"status": "cancelled"})
}

func (h *WSHandler) handlePlaceOrder(wsConn *WSConnection, req *WSRequest) {
	var params OrderRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	order, _, problem := h.provider.placeOrder(wsConn.bankID, wsConn.exchangeID, params)
	h.send(wsConn, req.ID, order, problem)
}

func (h *WSHandler) handleListOrders(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		Status          string `json:"status"`
		ClientReference string `json:"client_reference"`
		Page            int    `json:"page"`
		PerPage         int    `json:"per_page"`
	}
	if !h.optionalParams(wsConn, req, &params) {
		return
	}
	page, perPage := middleware.ValidPage(params.Page, params.PerPage)
	filters := repository.BankOrderFilters{Status: params.Status, ClientReference: params.ClientReference}
	orders, _, problem := h.provider.orders(wsConn.bankID, wsConn.exchangeID, filters, page, perPage)
	h.send(wsConn, req.ID, orders, problem)
}

func (h *WSHandler) handleGetOrder(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		OrderID uint64 `json:"order_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.OrderID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "order_id required")
		return
	}

	order, problem := h.provider.order(wsConn.bankID, params.OrderID)
	h.send(wsConn, req.ID, order, problem)
}

func (h *WSHandler) handleCancelOrder(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		OrderID uint64 `json:"order_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.OrderID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "order_id required")
		return
	}

	result, problem := h.provider.cancelOrder(wsConn.bankID, params.OrderID)
	h.send(wsConn, req.ID, result, problem)
}

// --- Settlement Methods ---

func (h *WSHandler) handleReceiveStock(wsConn *WSConnection, req *WSRequest) {
	var params ReceiveStockRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	answer, problem := h.provider.receiveStock(wsConn.bankID, &params)
	h.send(wsConn, req.ID, answer, problem)
}

func (h *WSHandler) handleReceivePayment(wsConn *WSConnection, req *WSRequest) {
	var params ReceivePaymentRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	answer, problem := h.provider.receivePayment(wsConn.bankID, &params)
	h.send(wsConn, req.ID, answer, problem)
}

// --- Helpers ---

// optionalParams reads parameters that may be left out. It answers with an error
// and returns false if they are there but cannot be read.
func (h *WSHandler) optionalParams(wsConn *WSConnection, req *WSRequest, params any) bool {
	if len(req.Params) == 0 {
		return true
	}
	if err := json.Unmarshal(req.Params, params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", "invalid params")
		return false
	}
	return true
}

// send answers with the result, or with the problem if there is one.
func (h *WSHandler) send(wsConn *WSConnection, id uint64, result any, problem *apiError) {
	if problem != nil {
		h.sendError(wsConn, id, problem.code, problem.message)
		return
	}
	h.sendResult(wsConn, id, result)
}

func (h *WSHandler) sendResult(wsConn *WSConnection, id uint64, result interface{}) {
	resp := WSResponse{ID: id, Result: result}
	msg, err := json.Marshal(resp)
	if err != nil {
		return
	}
	wsConn.Send(msg)
}

func (h *WSHandler) sendError(wsConn *WSConnection, id uint64, code, message string) {
	resp := WSResponse{ID: id, Error: &WSError{Code: code, Message: message}}
	msg, err := json.Marshal(resp)
	if err != nil {
		return
	}
	wsConn.Send(msg)
}
