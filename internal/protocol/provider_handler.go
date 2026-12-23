package protocol

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

type ProviderHandler struct {
	listingRepo  *repository.ListingRepository
	stockRepo    *repository.StockRepository
	exchangeRepo *repository.ExchangeRepository
	obRepo       *repository.OrderBookRepository
	historySvc   *service.HistoryService
	marketSvc    *service.MarketService
	settlements  *SettlementExecutor
	cache        *cache.Cache
}

func NewProviderHandler(
	listingRepo *repository.ListingRepository,
	stockRepo *repository.StockRepository,
	exchangeRepo *repository.ExchangeRepository,
	obRepo *repository.OrderBookRepository,
	historySvc *service.HistoryService,
	marketSvc *service.MarketService,
	settlements *SettlementExecutor,
	cache *cache.Cache,
) *ProviderHandler {
	return &ProviderHandler{
		listingRepo:  listingRepo,
		stockRepo:    stockRepo,
		exchangeRepo: exchangeRepo,
		obRepo:       obRepo,
		historySvc:   historySvc,
		marketSvc:    marketSvc,
		settlements:  settlements,
		cache:        cache,
	}
}

// parseExchangeID extracts and validates the exchange_id path parameter.
func parseExchangeID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("exchange_id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange_id")
		return 0, false
	}
	return id, true
}

// ---------------------------------------------------------------------------
// Market data endpoints
// ---------------------------------------------------------------------------

// ListStocks returns the stocks listed on the given exchange. It returns all of
// them, or one page if the request has a page or per_page parameter.
// GET /exchanges/:exchange_id/protocol/stocks
func (h *ProviderHandler) ListStocks(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	stocks, err := h.stocksOn(exchangeID, c.Query("sector"))
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch stocks")
		return
	}
	if c.Query("page") == "" && c.Query("per_page") == "" {
		middleware.ApiSuccess(c, stocks)
		return
	}
	page, perPage := middleware.Page(c)
	middleware.ApiSuccessPaginated(c, pageOf(stocks, page, perPage), page, perPage, int64(len(stocks)))
}

// GetStock returns a single stock by ticker on the given exchange.
// GET /exchanges/:exchange_id/protocol/stocks/:ticker
func (h *ProviderHandler) GetStock(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	stock, problem := h.stockOn(exchangeID, c.Param("ticker"))
	respond(c, stock, problem)
}

// ListListings returns all listings on the given exchange, optionally filtered by security_type.
// GET /exchanges/:exchange_id/protocol/listings
func (h *ProviderHandler) ListListings(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	result, err := h.listingsOn(exchangeID, c.Query("security_type"))
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listings")
		return
	}

	middleware.ApiSuccess(c, result)
}

// GetOrderBook returns the aggregated order book for a listing.
// GET /exchanges/:exchange_id/protocol/listings/:listing_id/orderbook
func (h *ProviderHandler) GetOrderBook(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	listingID, err := strconv.ParseUint(c.Param("listing_id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing_id")
		return
	}
	depth := 0
	if text := c.Query("depth"); text != "" {
		if depth, err = strconv.Atoi(text); err != nil || depth < 1 {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "depth must be a positive number")
			return
		}
	}
	book, problem := h.orderBook(exchangeID, listingID, depth)
	respond(c, book, problem)
}

// GetHistory returns candle data for a listing.
// GET /exchanges/:exchange_id/protocol/listings/:listing_id/history
func (h *ProviderHandler) GetHistory(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	listingID, err := strconv.ParseUint(c.Param("listing_id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing_id")
		return
	}
	if _, problem := h.listingOn(exchangeID, listingID); problem != nil {
		respond(c, nil, problem)
		return
	}

	candles, err := h.historySvc.GetCandles(listingID, c.Query("interval"), c.Query("from"), c.Query("to"))
	if errors.Is(err, service.ErrInvalidHistoryRequest) {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if err != nil {
		log.Printf("WARN: history of listing %d: %v", listingID, err)
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch history")
		return
	}

	middleware.ApiSuccess(c, candles)
}

// ---------------------------------------------------------------------------
// Trading endpoints
// ---------------------------------------------------------------------------

// Reserve creates a reservation by matching against the order book.
// POST /exchanges/:exchange_id/protocol/reserve
func (h *ProviderHandler) Reserve(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	var req ReserveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	reservation, problem := h.reserve(c.MustGet("bank_id").(uint64), exchangeID, req)
	respond(c, reservation, problem)
}

// GetReservation returns a reservation and its matches.
// GET /exchanges/:exchange_id/protocol/reserve/:id
func (h *ProviderHandler) GetReservation(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}

	reservation, problem := h.reservation(bankID, resID)
	respond(c, reservation, problem)
}

// ConfirmReservation confirms a pending reservation and starts its settlement.
// The trade is made when the settlement is complete.
// POST /exchanges/:exchange_id/protocol/reserve/:id/confirm
func (h *ProviderHandler) ConfirmReservation(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}

	var req ConfirmRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if !IsHTTPURL(req.CallbackURL) {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "callback_url must be an http or https address")
		return
	}

	result, problem := h.confirm(bankID, resID, req.CallbackURL)
	respond(c, result, problem)
}

// CancelReservation cancels a pending reservation.
// POST /exchanges/:exchange_id/protocol/reserve/:id/cancel
func (h *ProviderHandler) CancelReservation(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}

	if err := h.marketSvc.Cancel(bankID, resID); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}

	middleware.ApiSuccess(c, gin.H{"status": "cancelled"})
}

// PlaceOrder places a new order on the exchange. The status is 201 for a new order
// and 200 if the bank has placed it before with the same client reference.
// POST /exchanges/:exchange_id/protocol/orders
func (h *ProviderHandler) PlaceOrder(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	var req OrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	order, repeated, problem := h.placeOrder(c.MustGet("bank_id").(uint64), exchangeID, req)
	if problem != nil || repeated {
		respond(c, order, problem)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": order})
}

// ListOrders returns the orders of the bank on this exchange, newest first.
// GET /exchanges/:exchange_id/protocol/orders
func (h *ProviderHandler) ListOrders(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	page, perPage := middleware.Page(c)
	filters := repository.BankOrderFilters{Status: c.Query("status"), ClientReference: c.Query("client_reference")}
	orders, total, problem := h.orders(c.MustGet("bank_id").(uint64), exchangeID, filters, page, perPage)
	if problem != nil {
		respond(c, nil, problem)
		return
	}
	middleware.ApiSuccessPaginated(c, orders, page, perPage, total)
}

// GetOrder returns details of a specific order.
// GET /exchanges/:exchange_id/protocol/orders/:id
func (h *ProviderHandler) GetOrder(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}
	orderID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid order id")
		return
	}
	order, problem := h.order(c.MustGet("bank_id").(uint64), orderID)
	respond(c, order, problem)
}

// CancelOrder cancels an active order.
// DELETE /exchanges/:exchange_id/protocol/orders/:id
func (h *ProviderHandler) CancelOrder(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	orderID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid order id")
		return
	}

	result, problem := h.cancelOrder(bankID, orderID)
	respond(c, result, problem)
}

// resolveExchangeName resolves the exchange acronym for an exchange ID.
func (h *ProviderHandler) resolveExchangeName(exchangeID uint64) string {
	if exch, err := h.exchangeRepo.GetByID(exchangeID); err == nil {
		return exch.Acronym
	}
	return ""
}

// ReceivePayment takes money from a client.
// POST /exchanges/:exchange_id/protocol/receive-payment
func (h *ProviderHandler) ReceivePayment(c *gin.Context) {
	if _, ok := parseExchangeID(c); !ok {
		return
	}
	var req ReceivePaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	answer, problem := h.receivePayment(c.MustGet("bank_id").(uint64), &req)
	respond(c, answer, problem)
}

// ReceiveStock takes stock from a client.
// POST /exchanges/:exchange_id/protocol/receive-stock
func (h *ProviderHandler) ReceiveStock(c *gin.Context) {
	if _, ok := parseExchangeID(c); !ok {
		return
	}
	var req ReceiveStockRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	answer, problem := h.receiveStock(c.MustGet("bank_id").(uint64), &req)
	respond(c, answer, problem)
}
