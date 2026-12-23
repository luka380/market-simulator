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

type ListingHandler struct {
	service *service.ListingService
}

func NewListingHandler(svc *service.ListingService) *ListingHandler {
	return &ListingHandler{service: svc}
}

// List returns a paginated list of listings with optional security_type and exchange_id filters.
func (h *ListingHandler) List(c *gin.Context) {
	page, perPage := middleware.Page(c)

	exchangeID := uint64(0)
	if v := c.Query("exchange_id"); v != "" {
		parsed, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange_id")
			return
		}
		exchangeID = parsed
	}

	filters := repository.ListingFilters{
		SecurityType: c.Query("security_type"),
		ExchangeID:   exchangeID,
	}

	listings, total, err := h.service.ListListings(page, perPage, filters)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listings")
		return
	}
	middleware.ApiSuccessPaginated(c, listings, page, perPage, total)
}

// GetByID returns a single listing by ID.
func (h *ListingHandler) GetByID(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing id")
		return
	}

	listing, err := h.service.GetByID(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "listing not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listing")
		return
	}
	middleware.ApiSuccess(c, listing)
}

// GetDailyPrices returns the daily price history for a listing.
func (h *ListingHandler) GetDailyPrices(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing id")
		return
	}

	days := 30
	if v := c.Query("days"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil || parsed < 1 {
			middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid days parameter")
			return
		}
		days = parsed
	}

	prices, err := h.service.GetDailyPrices(id, days)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch daily prices")
		return
	}
	middleware.ApiSuccess(c, prices)
}
