package protocol

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(r *http.Request) bool { return true }, // allow all origins (faculty project)
}

// authTimeout is how long a new connection may stay unauthenticated.
const authTimeout = 10 * time.Second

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
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid exchange_id"})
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

	_ = wsConn.conn.SetReadDeadline(time.Now().Add(authTimeout))
	for {
		_, message, err := wsConn.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("WARN: ws read error: %v", err)
			}
			return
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
		wsConn.conn.Close()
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

func (h *WSHandler) handleSubscribe(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		Channels []string `json:"channels"`
		Tickers  []string `json:"tickers"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", "invalid subscribe params")
		return
	}

	wsConn.Subscribe(params.Channels, params.Tickers)
	h.sendResult(wsConn, req.ID, map[string]interface{}{
		"subscribed": params.Channels,
		"tickers":    params.Tickers,
	})
}

func (h *WSHandler) handleUnsubscribe(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		Channels []string `json:"channels"`
		Tickers  []string `json:"tickers"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", "invalid unsubscribe params")
		return
	}

	wsConn.Unsubscribe(params.Channels, params.Tickers)
	h.sendResult(wsConn, req.ID, map[string]interface{}{
		"unsubscribed": params.Channels,
		"tickers":      params.Tickers,
	})
}

// --- Market Data Methods ---

func (h *WSHandler) handleListStocks(wsConn *WSConnection, req *WSRequest) {
	listings, _, err := h.provider.listingRepo.ListPaginated(1, 1000, repository.ListingFilters{
		ExchangeID:   wsConn.exchangeID,
		SecurityType: "stock",
	})
	if err != nil {
		h.sendError(wsConn, req.ID, "internal_error", "failed to fetch stocks")
		return
	}

	var stocks []ProtocolStock
	for _, l := range listings {
		stock, err := h.provider.stockRepo.GetByID(l.SecurityID)
		if err != nil {
			continue
		}
		stocks = append(stocks, ProtocolStock{
			Ticker: stock.Ticker, Name: stock.Name, Price: l.Price,
			High: l.High, Low: l.Low, Volume: l.Volume, Change: l.Change,
		})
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

	stock, err := h.provider.stockRepo.FindByTicker(params.Ticker)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not found")
		return
	}
	listing, err := h.provider.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", wsConn.exchangeID)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not listed on this exchange")
		return
	}

	h.sendResult(wsConn, req.ID, ProtocolStock{
		Ticker: stock.Ticker, Name: stock.Name, Price: listing.Price,
		High: listing.High, Low: listing.Low, Volume: listing.Volume, Change: listing.Change,
	})
}

func (h *WSHandler) handleListListings(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		SecurityType string `json:"security_type"`
	}
	json.Unmarshal(req.Params, &params) // optional params, ignore error

	listings, _, err := h.provider.listingRepo.ListPaginated(1, 10000, repository.ListingFilters{
		ExchangeID:   wsConn.exchangeID,
		SecurityType: params.SecurityType,
	})
	if err != nil {
		h.sendError(wsConn, req.ID, "internal_error", "failed to fetch listings")
		return
	}

	var result []ProtocolListing
	for _, l := range listings {
		result = append(result, ProtocolListing{
			ListingID: l.ID, Ticker: h.provider.resolveTicker(l.SecurityID, l.SecurityType), SecurityType: l.SecurityType,
			Price: l.Price, High: l.High, Low: l.Low, Volume: l.Volume, Change: l.Change,
		})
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
	if params.Depth <= 0 {
		params.Depth = 20
	}

	bids, _ := h.provider.obRepo.GetActiveBids(params.ListingID, params.Depth)
	asks, _ := h.provider.obRepo.GetActiveAsks(params.ListingID, params.Depth)

	bidLevels := aggregateLevels(bids)
	askLevels := aggregateLevels(asks)

	marketPrice := decimal.Zero
	spread := decimal.Zero
	if len(bidLevels) > 0 && len(askLevels) > 0 {
		marketPrice = bidLevels[0].Price.Add(askLevels[0].Price).Div(decimal.NewFromInt(2))
		spread = askLevels[0].Price.Sub(bidLevels[0].Price)
	}

	h.sendResult(wsConn, req.ID, OrderBookResponse{
		ListingID: params.ListingID, MarketPrice: marketPrice, Spread: spread,
		Bids: bidLevels, Asks: askLevels,
	})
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
	if params.Interval == "" {
		params.Interval = "1h"
	}

	from := time.Now().AddDate(0, 0, -30)
	to := time.Now()
	if params.From != "" {
		if t, err := time.Parse(time.RFC3339, params.From); err == nil {
			from = t
		}
	}
	if params.To != "" {
		if t, err := time.Parse(time.RFC3339, params.To); err == nil {
			to = t
		}
	}

	candles, err := h.provider.historySvc.GetCandles(params.ListingID, params.Interval, from, to)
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
	if params.Direction != "buy" && params.Direction != "sell" {
		h.sendError(wsConn, req.ID, "validation_error", "direction must be 'buy' or 'sell'")
		return
	}
	if params.Quantity <= 0 {
		h.sendError(wsConn, req.ID, "validation_error", "quantity must be positive")
		return
	}

	stock, err := h.provider.stockRepo.FindByTicker(params.Ticker)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not found")
		return
	}
	listing, err := h.provider.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", wsConn.exchangeID)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not listed on this exchange")
		return
	}

	result, err := h.provider.marketSvc.Reserve(wsConn.bankID, listing.ID, params.Direction, params.Quantity)
	if err != nil {
		h.sendError(wsConn, req.ID, "insufficient_quantity", err.Error())
		return
	}

	var matches []ReserveMatch
	for _, m := range result.Matches {
		matches = append(matches, ReserveMatch{Price: m.Price, Quantity: m.Quantity})
	}

	h.sendResult(wsConn, req.ID, ReserveResponse{
		ReservationID: result.ReservationID, Direction: params.Direction,
		Ticker: params.Ticker, ListingID: listing.ID,
		Quantity:  result.TotalQuantity,
		Price:     result.TotalPrice.Div(decimal.NewFromInt(result.TotalQuantity)),
		TotalCost: result.TotalPrice, ExpiresAt: result.ExpiresAt, Matches: matches,
	})
}

func (h *WSHandler) handleGetReservation(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		ReservationID uint64 `json:"reservation_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.ReservationID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "reservation_id required")
		return
	}

	res, matches, err := h.provider.marketSvc.GetReservation(wsConn.bankID, params.ReservationID)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", err.Error())
		return
	}

	// Resolve ticker and exchange context
	ticker := ""
	exchangeName := ""
	if listing, lerr := h.provider.listingRepo.GetByID(res.ListingID); lerr == nil {
		ticker = h.provider.resolveTicker(listing.SecurityID, listing.SecurityType)
		exchangeName = h.provider.resolveExchangeName(listing.ExchangeID)
	}

	h.sendResult(wsConn, req.ID, map[string]interface{}{
		"reservation":   res,
		"matches":       matches,
		"ticker":        ticker,
		"exchange_name": exchangeName,
	})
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

	if err := h.provider.confirmAndSettle(wsConn.bankID, params.ReservationID, params.CallbackURL); err != nil {
		h.sendError(wsConn, req.ID, "confirm_failed", err.Error())
		return
	}

	h.sendResult(wsConn, req.ID, map[string]interface{}{"status": "confirmed", "settlement": "in_progress"})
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
	if params.Direction != "buy" && params.Direction != "sell" {
		h.sendError(wsConn, req.ID, "validation_error", "direction must be 'buy' or 'sell'")
		return
	}
	validTypes := map[string]bool{"market": true, "limit": true, "stop": true, "stop_limit": true}
	if !validTypes[params.OrderType] {
		h.sendError(wsConn, req.ID, "validation_error", "invalid order_type")
		return
	}
	if params.Quantity <= 0 {
		h.sendError(wsConn, req.ID, "validation_error", "quantity must be positive")
		return
	}

	stock, err := h.provider.stockRepo.FindByTicker(params.Ticker)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not found")
		return
	}
	listing, err := h.provider.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", wsConn.exchangeID)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", "stock not listed on this exchange")
		return
	}

	placeReq := service.PlaceOrderRequest{
		ListingID: listing.ID, Direction: params.Direction, OrderType: params.OrderType,
		Quantity: params.Quantity, LimitValue: params.LimitValue, StopValue: params.StopValue,
		AllOrNone: params.AllOrNone,
	}

	result, err := h.provider.marketSvc.PlaceOrder(wsConn.bankID, placeReq)
	if err != nil {
		h.sendError(wsConn, req.ID, "order_failed", err.Error())
		return
	}

	var fills []OrderFill
	for _, f := range result.Fills {
		fills = append(fills, OrderFill{Price: f.Price, Quantity: f.Quantity, TotalCost: f.TotalCost, FilledAt: f.FilledAt})
	}

	h.sendResult(wsConn, req.ID, OrderResponse{
		OrderID: result.OrderID, Status: result.Status, Direction: result.Direction,
		OrderType: result.OrderType, Ticker: params.Ticker, ListingID: listing.ID,
		Quantity: result.Quantity, FilledQuantity: result.FilledQuantity,
		RemainingQuantity: result.RemainingQuantity, LimitValue: result.LimitValue,
		StopValue: result.StopValue, Fills: fills, TotalFilledCost: result.TotalFilledCost,
	})
}

func (h *WSHandler) handleGetOrder(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		OrderID uint64 `json:"order_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.OrderID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "order_id required")
		return
	}

	result, err := h.provider.marketSvc.GetOrder(wsConn.bankID, params.OrderID)
	if err != nil {
		h.sendError(wsConn, req.ID, "not_found", err.Error())
		return
	}

	var fills []OrderFill
	for _, f := range result.Fills {
		fills = append(fills, OrderFill{Price: f.Price, Quantity: f.Quantity, TotalCost: f.TotalCost, FilledAt: f.FilledAt})
	}

	h.sendResult(wsConn, req.ID, OrderResponse{
		OrderID: result.OrderID, Status: result.Status, Direction: result.Direction,
		OrderType: result.OrderType, Ticker: result.Ticker, ListingID: result.ListingID,
		Quantity: result.Quantity, FilledQuantity: result.FilledQuantity,
		RemainingQuantity: result.RemainingQuantity, LimitValue: result.LimitValue,
		StopValue: result.StopValue, Fills: fills, TotalFilledCost: result.TotalFilledCost,
	})
}

func (h *WSHandler) handleCancelOrder(wsConn *WSConnection, req *WSRequest) {
	var params struct {
		OrderID uint64 `json:"order_id"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.OrderID == 0 {
		h.sendError(wsConn, req.ID, "validation_error", "order_id required")
		return
	}

	if err := h.provider.marketSvc.CancelOrder(wsConn.bankID, params.OrderID); err != nil {
		h.sendError(wsConn, req.ID, "cancel_failed", err.Error())
		return
	}

	h.sendResult(wsConn, req.ID, map[string]interface{}{"status": "cancelled"})
}

// --- Settlement Methods ---

func (h *WSHandler) handleReceiveStock(wsConn *WSConnection, req *WSRequest) {
	var params ReceiveStockRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	log.Printf("ws: received stock %s: %s x%d", params.Type, params.Ticker, params.Quantity)
	h.sendResult(wsConn, req.ID, SettlementResponse{Status: "accepted"})
}

func (h *WSHandler) handleReceivePayment(wsConn *WSConnection, req *WSRequest) {
	var params ReceivePaymentRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		h.sendError(wsConn, req.ID, "validation_error", err.Error())
		return
	}
	log.Printf("ws: received payment %s: %s %s", params.Type, params.Amount.String(), params.Currency)
	if err := h.provider.recordPayment(wsConn.bankID, &params); err != nil {
		h.sendError(wsConn, req.ID, "payment_rejected", err.Error())
		return
	}
	h.sendResult(wsConn, req.ID, SettlementResponse{Status: "accepted"})
}

// --- Helpers ---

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
