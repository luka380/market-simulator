package protocol

import (
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

type ProviderHandler struct {
	listingRepo  *repository.ListingRepository
	stockRepo    *repository.StockRepository
	futuresRepo  *repository.FuturesRepository
	forexRepo    *repository.ForexRepository
	optionRepo   *repository.OptionRepository
	exchangeRepo *repository.ExchangeRepository
	obRepo       *repository.OrderBookRepository
	historySvc   *service.HistoryService
	marketSvc    *service.MarketService
	bankRepo     *repository.BankRepository
	externalRepo *repository.ExternalExchangeRepository
	settlements  *SettlementExecutor
}

func NewProviderHandler(
	listingRepo *repository.ListingRepository,
	stockRepo *repository.StockRepository,
	futuresRepo *repository.FuturesRepository,
	forexRepo *repository.ForexRepository,
	optionRepo *repository.OptionRepository,
	exchangeRepo *repository.ExchangeRepository,
	obRepo *repository.OrderBookRepository,
	historySvc *service.HistoryService,
	marketSvc *service.MarketService,
	bankRepo *repository.BankRepository,
	externalRepo *repository.ExternalExchangeRepository,
	settlements *SettlementExecutor,
) *ProviderHandler {
	return &ProviderHandler{
		listingRepo:  listingRepo,
		stockRepo:    stockRepo,
		futuresRepo:  futuresRepo,
		forexRepo:    forexRepo,
		optionRepo:   optionRepo,
		exchangeRepo: exchangeRepo,
		obRepo:       obRepo,
		historySvc:   historySvc,
		marketSvc:    marketSvc,
		bankRepo:     bankRepo,
		externalRepo: externalRepo,
		settlements:  settlements,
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
// Task 5: Market data endpoints
// ---------------------------------------------------------------------------

// ListStocks returns all stocks listed on the given exchange.
// GET /exchanges/:exchange_id/protocol/stocks
func (h *ProviderHandler) ListStocks(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	listings, _, err := h.listingRepo.ListPaginated(1, 10000, repository.ListingFilters{
		ExchangeID:   exchangeID,
		SecurityType: "stock",
	})
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listings")
		return
	}

	stocks := make([]ProtocolStock, 0, len(listings))
	for _, listing := range listings {
		stock, err := h.stockRepo.GetByID(listing.SecurityID)
		if err != nil {
			continue
		}
		stocks = append(stocks, ProtocolStock{
			Ticker: stock.Ticker,
			Name:   stock.Name,
			Price:  listing.Price,
			High:   listing.High,
			Low:    listing.Low,
			Volume: listing.Volume,
			Change: listing.Change,
		})
	}

	middleware.ApiSuccess(c, stocks)
}

// GetStock returns a single stock by ticker on the given exchange.
// GET /exchanges/:exchange_id/protocol/stocks/:ticker
func (h *ProviderHandler) GetStock(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	ticker := c.Param("ticker")
	stock, err := h.stockRepo.FindByTicker(ticker)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not found")
		return
	}

	listing, err := h.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", exchangeID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not listed on this exchange")
		return
	}

	middleware.ApiSuccess(c, ProtocolStock{
		Ticker: stock.Ticker,
		Name:   stock.Name,
		Price:  listing.Price,
		High:   listing.High,
		Low:    listing.Low,
		Volume: listing.Volume,
		Change: listing.Change,
	})
}

// ListListings returns all listings on the given exchange, optionally filtered by security_type.
// GET /exchanges/:exchange_id/protocol/listings
func (h *ProviderHandler) ListListings(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}

	filters := repository.ListingFilters{
		ExchangeID:   exchangeID,
		SecurityType: c.Query("security_type"),
	}

	listings, _, err := h.listingRepo.ListPaginated(1, 10000, filters)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listings")
		return
	}

	result := make([]ProtocolListing, 0, len(listings))
	for _, listing := range listings {
		pl := ProtocolListing{
			ListingID:    listing.ID,
			Ticker:       h.resolveTicker(listing.SecurityID, listing.SecurityType),
			SecurityType: listing.SecurityType,
			Price:        listing.Price,
			High:         listing.High,
			Low:          listing.Low,
			Volume:       listing.Volume,
			Change:       listing.Change,
		}

		result = append(result, pl)
	}

	middleware.ApiSuccess(c, result)
}

// GetOrderBook returns the aggregated order book for a listing.
// GET /exchanges/:exchange_id/protocol/listings/:listing_id/orderbook
func (h *ProviderHandler) GetOrderBook(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}

	listingID, err := strconv.ParseUint(c.Param("listing_id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing_id")
		return
	}

	listing, err := h.listingRepo.GetByID(listingID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "listing not found")
		return
	}

	bids, err := h.obRepo.GetActiveBids(listingID, 100)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch bids")
		return
	}

	asks, err := h.obRepo.GetActiveAsks(listingID, 100)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch asks")
		return
	}

	bidLevels := aggregateLevels(bids)
	askLevels := aggregateLevels(asks)

	// Compute market price and spread
	marketPrice := listing.Price
	spread := decimal.Zero
	if len(bidLevels) > 0 && len(askLevels) > 0 {
		spread = askLevels[0].Price.Sub(bidLevels[0].Price)
	}

	// Resolve ticker for response
	ticker := h.resolveTicker(listing.SecurityID, listing.SecurityType)

	middleware.ApiSuccess(c, OrderBookResponse{
		ListingID:   listingID,
		Ticker:      ticker,
		MarketPrice: marketPrice,
		Spread:      spread,
		Bids:        bidLevels,
		Asks:        askLevels,
	})
}

// aggregateLevels groups order book entries by price into aggregated levels.
func aggregateLevels(entries []model.OrderBookEntry) []OrderBookLevel {
	if len(entries) == 0 {
		return []OrderBookLevel{}
	}

	levelMap := make(map[string]*OrderBookLevel)
	var order []string

	for _, e := range entries {
		if e.Price == nil {
			continue
		}
		key := e.Price.String()
		if lvl, exists := levelMap[key]; exists {
			lvl.TotalQuantity += e.RemainingQuantity
		} else {
			levelMap[key] = &OrderBookLevel{
				Price:         *e.Price,
				TotalQuantity: e.RemainingQuantity,
			}
			order = append(order, key)
		}
	}

	levels := make([]OrderBookLevel, 0, len(order))
	for _, key := range order {
		levels = append(levels, *levelMap[key])
	}
	return levels
}

// GetHistory returns candle data for a listing.
// GET /exchanges/:exchange_id/protocol/listings/:listing_id/history
func (h *ProviderHandler) GetHistory(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}

	listingID, err := strconv.ParseUint(c.Param("listing_id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing_id")
		return
	}

	interval := c.DefaultQuery("interval", "1h")
	validIntervals := map[string]bool{"1m": true, "5m": true, "15m": true, "1h": true, "4h": true, "1d": true}
	if !validIntervals[interval] {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "interval must be 1m, 5m, 15m, 1h, 4h, or 1d")
		return
	}

	fromStr := c.Query("from")
	toStr := c.Query("to")

	var from, to time.Time
	if fromStr == "" {
		from = time.Now().AddDate(0, 0, -30)
	} else {
		from, err = time.Parse(time.RFC3339, fromStr)
		if err != nil {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "from must be RFC3339 format")
			return
		}
	}
	if toStr == "" {
		to = time.Now()
	} else {
		to, err = time.Parse(time.RFC3339, toStr)
		if err != nil {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "to must be RFC3339 format")
			return
		}
	}

	candles, err := h.historySvc.GetCandles(listingID, interval, from, to)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	middleware.ApiSuccess(c, candles)
}

// ---------------------------------------------------------------------------
// Task 6: Trading endpoints
// ---------------------------------------------------------------------------

// Reserve creates a reservation by matching against the order book.
// POST /exchanges/:exchange_id/protocol/reserve
func (h *ProviderHandler) Reserve(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	var req ReserveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if req.Direction != "buy" && req.Direction != "sell" {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "direction must be 'buy' or 'sell'")
		return
	}
	if req.Quantity <= 0 {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "quantity must be positive")
		return
	}

	// Resolve ticker to listing on this exchange
	stock, err := h.stockRepo.FindByTicker(req.Ticker)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not found")
		return
	}
	listing, err := h.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", exchangeID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not listed on this exchange")
		return
	}

	result, err := h.marketSvc.Reserve(bankID, listing.ID, req.Direction, req.Quantity)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "reserve_failed", err.Error())
		return
	}

	// Convert matches
	matches := make([]ReserveMatch, 0, len(result.Matches))
	for _, m := range result.Matches {
		matches = append(matches, ReserveMatch{
			Price:    m.Price,
			Quantity: m.Quantity,
		})
	}

	middleware.ApiSuccess(c, ReserveResponse{
		ReservationID: result.ReservationID,
		Direction:     result.Direction,
		Ticker:        req.Ticker,
		ListingID:     listing.ID,
		Quantity:      result.TotalQuantity,
		Price:         result.TotalPrice,
		TotalCost:     result.TotalPrice,
		ExpiresAt:     result.ExpiresAt,
		Matches:       matches,
	})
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

	res, matches, err := h.marketSvc.GetReservation(bankID, resID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", err.Error())
		return
	}

	// Resolve ticker and exchange context for the reservation's listing
	ticker := ""
	exchangeName := ""
	if listing, lerr := h.listingRepo.GetByID(res.ListingID); lerr == nil {
		ticker = h.resolveTicker(listing.SecurityID, listing.SecurityType)
		exchangeName = h.resolveExchangeName(listing.ExchangeID)
	}

	middleware.ApiSuccess(c, gin.H{
		"reservation":   res,
		"matches":       matches,
		"ticker":        ticker,
		"exchange_name": exchangeName,
	})
}

// ConfirmReservation confirms a pending reservation.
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

	if err := h.confirmAndSettle(bankID, resID, req.CallbackURL); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "confirm_failed", err.Error())
		return
	}

	middleware.ApiSuccess(c, gin.H{"status": "confirmed", "settlement": "in_progress"})
}

// confirmAndSettle confirms a reservation and starts its settlement in the
// background. The trade stands even if the settlement cannot be recorded.
func (h *ProviderHandler) confirmAndSettle(bankID, reservationID uint64, callbackURL string) error {
	if err := h.marketSvc.Confirm(bankID, reservationID); err != nil {
		return err
	}

	res, _, err := h.marketSvc.GetReservation(bankID, reservationID)
	if err != nil {
		log.Printf("WARN: settle reservation %d: %v", reservationID, err)
		return nil
	}
	ticker := ""
	if listing, err := h.listingRepo.GetByID(res.ListingID); err == nil {
		ticker = h.resolveTicker(listing.SecurityID, listing.SecurityType)
	}
	settlement, err := h.settlements.CreateSettlement(&res.ID, nil, res.Direction, ticker, res.TotalQuantity, res.TotalPrice, callbackURL)
	if err != nil {
		log.Printf("WARN: settle reservation %d: %v", reservationID, err)
		return nil
	}

	// Banks that registered an exchange of their own gave us a key for it.
	key := ""
	if ext, err := h.externalRepo.FindByBankID(bankID); err == nil {
		key = ext.ProtocolKey
	}
	go h.settlements.Settle(settlement, key, bankID)
	return nil
}

// recordPayment books a client's payment for a reservation it confirmed.
func (h *ProviderHandler) recordPayment(bankID uint64, req *ReceivePaymentRequest) error {
	if req.Type != "payment" || req.ReservationID == nil {
		return nil // reversals and standing orders are only acknowledged
	}
	if _, _, err := h.marketSvc.GetReservation(bankID, *req.ReservationID); err != nil {
		return err
	}
	return h.settlements.RecordPayment(*req.ReservationID, req.Amount)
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

// PlaceOrder places a new order on the exchange.
// POST /exchanges/:exchange_id/protocol/orders
func (h *ProviderHandler) PlaceOrder(c *gin.Context) {
	exchangeID, ok := parseExchangeID(c)
	if !ok {
		return
	}
	bankID := c.MustGet("bank_id").(uint64)

	var req OrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	// Validate direction
	if req.Direction != "buy" && req.Direction != "sell" {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "direction must be 'buy' or 'sell'")
		return
	}

	// Validate order_type
	validTypes := map[string]bool{"market": true, "limit": true, "stop": true, "stop_limit": true}
	if !validTypes[req.OrderType] {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "order_type must be market, limit, stop, or stop_limit")
		return
	}

	// Validate quantity
	if req.Quantity <= 0 {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "quantity must be positive")
		return
	}

	// Validate limit/stop requirements
	if (req.OrderType == "limit" || req.OrderType == "stop_limit") && req.LimitValue == nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "limit_value required for limit/stop_limit orders")
		return
	}
	if (req.OrderType == "stop" || req.OrderType == "stop_limit") && req.StopValue == nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "stop_value required for stop/stop_limit orders")
		return
	}

	// Resolve ticker to listing on this exchange
	stock, err := h.stockRepo.FindByTicker(req.Ticker)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not found")
		return
	}
	listing, err := h.listingRepo.FindBySecurityAndExchange(stock.ID, "stock", exchangeID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not listed on this exchange")
		return
	}

	result, err := h.marketSvc.PlaceOrder(bankID, service.PlaceOrderRequest{
		ListingID:  listing.ID,
		Direction:  req.Direction,
		OrderType:  req.OrderType,
		Quantity:   req.Quantity,
		LimitValue: req.LimitValue,
		StopValue:  req.StopValue,
		AllOrNone:  req.AllOrNone,
	})
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "order_failed", err.Error())
		return
	}

	// Convert fills
	fills := make([]OrderFill, 0, len(result.Fills))
	for _, f := range result.Fills {
		fills = append(fills, OrderFill{
			Price:     f.Price,
			Quantity:  f.Quantity,
			TotalCost: f.TotalCost,
			FilledAt:  f.FilledAt,
		})
	}

	c.JSON(http.StatusCreated, gin.H{"data": OrderResponse{
		OrderID:           result.OrderID,
		Status:            result.Status,
		Direction:         result.Direction,
		OrderType:         result.OrderType,
		Ticker:            req.Ticker,
		ListingID:         listing.ID,
		Quantity:          result.Quantity,
		FilledQuantity:    result.FilledQuantity,
		RemainingQuantity: result.RemainingQuantity,
		LimitValue:        result.LimitValue,
		StopValue:         result.StopValue,
		Fills:             fills,
		TotalFilledCost:   result.TotalFilledCost,
	}})
}

// GetOrder returns details of a specific order.
// GET /exchanges/:exchange_id/protocol/orders/:id
func (h *ProviderHandler) GetOrder(c *gin.Context) {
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

	result, err := h.marketSvc.GetOrder(bankID, orderID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", err.Error())
		return
	}

	// Convert fills
	fills := make([]OrderFill, 0, len(result.Fills))
	for _, f := range result.Fills {
		fills = append(fills, OrderFill{
			Price:     f.Price,
			Quantity:  f.Quantity,
			TotalCost: f.TotalCost,
			FilledAt:  f.FilledAt,
		})
	}

	middleware.ApiSuccess(c, OrderResponse{
		OrderID:           result.OrderID,
		Status:            result.Status,
		Direction:         result.Direction,
		OrderType:         result.OrderType,
		Ticker:            result.Ticker,
		ListingID:         result.ListingID,
		Quantity:          result.Quantity,
		FilledQuantity:    result.FilledQuantity,
		RemainingQuantity: result.RemainingQuantity,
		LimitValue:        result.LimitValue,
		StopValue:         result.StopValue,
		Fills:             fills,
		TotalFilledCost:   result.TotalFilledCost,
	})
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

	if err := h.marketSvc.CancelOrder(bankID, orderID); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}

	middleware.ApiSuccess(c, gin.H{"status": "cancelled"})
}

// resolveTicker resolves the ticker symbol for any security type.
func (h *ProviderHandler) resolveTicker(securityID uint64, securityType string) string {
	switch securityType {
	case "stock":
		if stock, err := h.stockRepo.GetByID(securityID); err == nil {
			return stock.Ticker
		}
	case "futures":
		if fc, err := h.futuresRepo.GetByID(securityID); err == nil {
			return fc.Ticker
		}
	case "forex":
		if fp, err := h.forexRepo.GetByID(securityID); err == nil {
			return fp.Ticker
		}
	case "option":
		if opt, err := h.optionRepo.GetByID(securityID); err == nil {
			return opt.Ticker
		}
	}
	return ""
}

// resolveExchangeName resolves the exchange acronym for an exchange ID.
func (h *ProviderHandler) resolveExchangeName(exchangeID uint64) string {
	if exch, err := h.exchangeRepo.GetByID(exchangeID); err == nil {
		return exch.Acronym
	}
	return ""
}

// ReceivePayment handles POST /exchanges/:exchange_id/protocol/receive-payment
// This is the provider-side endpoint for receiving payment from a counterparty.
func (h *ProviderHandler) ReceivePayment(c *gin.Context) {
	_, ok := parseExchangeID(c)
	if !ok {
		return
	}

	var req ReceivePaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if err := h.recordPayment(c.MustGet("bank_id").(uint64), &req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "payment_rejected", err.Error())
		return
	}

	middleware.ApiSuccess(c, SettlementResponse{Status: "accepted"})
}
