package protocol

import (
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
	listingRepo *repository.ListingRepository
	stockRepo   *repository.StockRepository
	obRepo      *repository.OrderBookRepository
	historySvc  *service.HistoryService
	marketSvc   *service.MarketService
	bankRepo    *repository.BankRepository
}

func NewProviderHandler(
	listingRepo *repository.ListingRepository,
	stockRepo *repository.StockRepository,
	obRepo *repository.OrderBookRepository,
	historySvc *service.HistoryService,
	marketSvc *service.MarketService,
	bankRepo *repository.BankRepository,
) *ProviderHandler {
	return &ProviderHandler{
		listingRepo: listingRepo,
		stockRepo:   stockRepo,
		obRepo:      obRepo,
		historySvc:   historySvc,
		marketSvc:    marketSvc,
		bankRepo:     bankRepo,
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
			SecurityType: listing.SecurityType,
			Price:        listing.Price,
			High:         listing.High,
			Low:          listing.Low,
			Volume:       listing.Volume,
			Change:       listing.Change,
		}

		// For stocks, resolve the ticker from the stock table
		if listing.SecurityType == "stock" {
			stock, err := h.stockRepo.GetByID(listing.SecurityID)
			if err == nil {
				pl.Ticker = stock.Ticker
			}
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
	ticker := ""
	if listing.SecurityType == "stock" {
		stock, err := h.stockRepo.GetByID(listing.SecurityID)
		if err == nil {
			ticker = stock.Ticker
		}
	}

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
