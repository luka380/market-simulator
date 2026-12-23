package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
	"gorm.io/gorm"
)

type SecurityHandler struct {
	service *service.SecurityService
}

func NewSecurityHandler(svc *service.SecurityService) *SecurityHandler {
	return &SecurityHandler{service: svc}
}

// ListStocks returns a paginated list of stocks with optional sector/exchange filters.
func (h *SecurityHandler) ListStocks(c *gin.Context) {
	page, perPage := middleware.Page(c)

	exchangeID, ok := queryID(c, "exchange_id")
	if !ok {
		return
	}

	filters := repository.StockFilters{
		Sector:   c.Query("sector"),
		Exchange: exchangeID,
		Search:   c.Query("search"),
	}

	stocks, total, err := h.service.ListStocks(page, perPage, filters)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch stocks")
		return
	}
	middleware.ApiSuccessPaginated(c, stocks, page, perPage, total)
}

// GetStock returns a single stock by ticker.
func (h *SecurityHandler) GetStock(c *gin.Context) {
	ticker := c.Param("ticker")
	stock, err := h.service.GetStock(ticker)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "stock not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch stock")
		return
	}
	middleware.ApiSuccess(c, stock)
}

// GetStockListings returns the listings for a given stock ticker.
func (h *SecurityHandler) GetStockListings(c *gin.Context) {
	ticker := c.Param("ticker")
	listings, err := h.service.GetStockListings(ticker)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "stock or listing not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch stock listings")
		return
	}
	middleware.ApiSuccess(c, listings)
}

// ListFutures returns a paginated list of futures contracts with optional
// exchange and settlement filters.
func (h *SecurityHandler) ListFutures(c *gin.Context) {
	page, perPage := middleware.Page(c)
	exchangeID, ok := queryID(c, "exchange_id")
	if !ok {
		return
	}
	before, ok := queryDate(c, "settlement_before")
	if !ok {
		return
	}
	futures, total, err := h.service.ListFutures(page, perPage, repository.FuturesFilters{
		ExchangeID: exchangeID, SettlementBefore: before,
	})
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch futures")
		return
	}
	middleware.ApiSuccessPaginated(c, futures, page, perPage, total)
}

// GetFutures returns a single futures contract by ticker.
func (h *SecurityHandler) GetFutures(c *gin.Context) {
	ticker := c.Param("ticker")
	fc, err := h.service.GetFutures(ticker)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "futures contract not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch futures contract")
		return
	}
	middleware.ApiSuccess(c, fc)
}

// ListForex returns the forex pairs, optionally of one base currency or
// liquidity.
func (h *SecurityHandler) ListForex(c *gin.Context) {
	pairs, err := h.service.ListForex(repository.ForexFilters{
		BaseCurrency: strings.ToUpper(c.Query("base_currency")), Liquidity: c.Query("liquidity"),
	})
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch forex pairs")
		return
	}
	middleware.ApiSuccess(c, pairs)
}

// GetForex returns a single forex pair by ticker.
func (h *SecurityHandler) GetForex(c *gin.Context) {
	ticker := c.Param("ticker")
	pair, err := h.service.GetForex(ticker)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "forex pair not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch forex pair")
		return
	}
	middleware.ApiSuccess(c, pair)
}

// ListOptions returns a paginated list of options with optional stock, type and
// settlement date filters.
func (h *SecurityHandler) ListOptions(c *gin.Context) {
	page, perPage := middleware.Page(c)
	stockID, ok := queryID(c, "stock_id")
	if !ok {
		return
	}
	settlement, ok := queryDate(c, "settlement_date")
	if !ok {
		return
	}
	kind := strings.ToUpper(c.Query("option_type"))
	if kind != "" && kind != "CALL" && kind != "PUT" {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "option_type must be CALL or PUT")
		return
	}

	options, total, err := h.service.ListOptions(page, perPage, repository.OptionFilters{
		StockID: stockID, StockTicker: c.Query("stock_ticker"), OptionType: kind, SettlementDate: settlement,
	})
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch options")
		return
	}
	middleware.ApiSuccessPaginated(c, options, page, perPage, total)
}

// queryID reads an optional ID from the query. It answers the request itself and
// returns false if the value is not valid.
func queryID(c *gin.Context, name string) (uint64, bool) {
	text := c.Query(name)
	if text == "" {
		return 0, true
	}
	id, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid "+name)
	}
	return id, err == nil
}

// queryDate does the same for a date such as 2026-06-01.
func queryDate(c *gin.Context, name string) (time.Time, bool) {
	text := c.Query(name)
	if text == "" {
		return time.Time{}, true
	}
	date, err := time.Parse(time.DateOnly, text)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", name+" must be a date such as 2026-06-01")
	}
	return date, err == nil
}

// GetOption returns a single option by ticker.
func (h *SecurityHandler) GetOption(c *gin.Context) {
	ticker := c.Param("ticker")
	option, err := h.service.GetOption(ticker)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "option not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch option")
		return
	}
	middleware.ApiSuccess(c, option)
}
