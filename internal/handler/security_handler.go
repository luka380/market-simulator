package handler

import (
	"errors"
	"net/http"
	"strconv"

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

// maxPerPage limits how many rows one request can ask for.
const maxPerPage = 500

func parsePage(c *gin.Context) (int, int) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}
	perPage, err := strconv.Atoi(c.DefaultQuery("per_page", "20"))
	if err != nil || perPage < 1 {
		perPage = 20
	}
	return page, min(perPage, maxPerPage)
}

// ListStocks returns a paginated list of stocks with optional sector/exchange filters.
func (h *SecurityHandler) ListStocks(c *gin.Context) {
	page, perPage := parsePage(c)

	exchangeID := uint64(0)
	if v := c.Query("exchange_id"); v != "" {
		parsed, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange_id")
			return
		}
		exchangeID = parsed
	}

	filters := repository.StockFilters{
		Sector:   c.Query("sector"),
		Exchange: exchangeID,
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

// ListFutures returns a paginated list of futures contracts.
func (h *SecurityHandler) ListFutures(c *gin.Context) {
	page, perPage := parsePage(c)
	futures, total, err := h.service.ListFutures(page, perPage)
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

// ListForex returns all forex pairs.
func (h *SecurityHandler) ListForex(c *gin.Context) {
	pairs, err := h.service.ListForex()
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

// ListOptions returns a paginated list of options with optional stock_id filter.
func (h *SecurityHandler) ListOptions(c *gin.Context) {
	page, perPage := parsePage(c)

	stockID := uint64(0)
	if v := c.Query("stock_id"); v != "" {
		parsed, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid stock_id")
			return
		}
		stockID = parsed
	}

	options, total, err := h.service.ListOptions(page, perPage, stockID)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch options")
		return
	}
	middleware.ApiSuccessPaginated(c, options, page, perPage, total)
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
