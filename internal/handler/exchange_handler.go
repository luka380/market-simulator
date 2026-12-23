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

type ExchangeHandler struct {
	service    *service.ExchangeService
	listingSvc *service.ListingService
}

func NewExchangeHandler(svc *service.ExchangeService, listingSvc *service.ListingService) *ExchangeHandler {
	return &ExchangeHandler{service: svc, listingSvc: listingSvc}
}

// List returns the stock exchanges, optionally filtered by currency, polity or a
// search text.
func (h *ExchangeHandler) List(c *gin.Context) {
	exchanges, err := h.service.List(repository.ExchangeFilters{
		Currency: c.Query("currency"), Polity: c.Query("polity"), Search: c.Query("search"),
	})
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch exchanges")
		return
	}
	middleware.ApiSuccess(c, exchanges)
}

// GetByID returns a single stock exchange by ID.
func (h *ExchangeHandler) GetByID(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange id")
		return
	}

	exchange, err := h.service.GetByID(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			middleware.ApiError(c, http.StatusNotFound, "not_found", "exchange not found")
			return
		}
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch exchange")
		return
	}
	middleware.ApiSuccess(c, exchange)
}

func (h *ExchangeHandler) ListListings(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid exchange id")
		return
	}

	page, perPage := middleware.Page(c)
	securityType := c.Query("security_type")

	filters := repository.ListingFilters{
		ExchangeID:   id,
		SecurityType: securityType,
	}
	listings, total, err := h.listingSvc.ListListings(page, perPage, filters)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch listings")
		return
	}
	middleware.ApiSuccessPaginated(c, listings, page, perPage, total)
}
