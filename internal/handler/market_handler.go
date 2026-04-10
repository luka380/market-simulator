package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

type MarketHandler struct {
	marketService *service.MarketService
}

func NewMarketHandler(marketService *service.MarketService) *MarketHandler {
	return &MarketHandler{marketService: marketService}
}

// Reserve - POST /api/market/reserve
// Body: {"listing_id": 1, "direction": "buy", "quantity": 50}
func (h *MarketHandler) Reserve(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	var req struct {
		ListingID uint64 `json:"listing_id" binding:"required"`
		Direction string `json:"direction" binding:"required"`
		Quantity  int64  `json:"quantity" binding:"required"`
	}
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

	result, err := h.marketService.Reserve(bankID, req.ListingID, req.Direction, req.Quantity)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "reserve_failed", err.Error())
		return
	}
	middleware.ApiSuccess(c, result)
}

// ConfirmReservation - POST /api/market/reserve/:id/confirm
func (h *MarketHandler) ConfirmReservation(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}
	if err := h.marketService.Confirm(bankID, resID); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "confirm_failed", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"status": "confirmed"})
}

// CancelReservation - POST /api/market/reserve/:id/cancel
func (h *MarketHandler) CancelReservation(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}
	if err := h.marketService.Cancel(bankID, resID); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"status": "cancelled"})
}

// GetReservation - GET /api/market/reserve/:id
func (h *MarketHandler) GetReservation(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	resID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid reservation id")
		return
	}
	res, matches, err := h.marketService.GetReservation(bankID, resID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"reservation": res, "matches": matches})
}

// PlaceOrder - POST /api/market/orders
// Body: {"listing_id": 1, "direction": "buy", "order_type": "limit", "quantity": 10, "limit_value": "100.50"}
func (h *MarketHandler) PlaceOrder(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	var req service.PlaceOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if req.Direction != "buy" && req.Direction != "sell" {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "direction must be 'buy' or 'sell'")
		return
	}
	validTypes := map[string]bool{"market": true, "limit": true, "stop": true, "stop_limit": true}
	if !validTypes[req.OrderType] {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "order_type must be market, limit, stop, or stop_limit")
		return
	}
	if req.Quantity <= 0 {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "quantity must be positive")
		return
	}
	if (req.OrderType == "limit" || req.OrderType == "stop_limit") && req.LimitValue == nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "limit_value required for limit/stop_limit orders")
		return
	}
	if (req.OrderType == "stop" || req.OrderType == "stop_limit") && req.StopValue == nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "stop_value required for stop/stop_limit orders")
		return
	}

	result, err := h.marketService.PlaceOrder(bankID, req)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "order_failed", err.Error())
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": result})
}

// ListOrders - GET /api/market/orders?status=active&direction=buy&listing_id=1
func (h *MarketHandler) ListOrders(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	filters := repository.BankOrderFilters{
		Status:    c.Query("status"),
		Direction: c.Query("direction"),
	}
	if lid := c.Query("listing_id"); lid != "" {
		if id, err := strconv.ParseUint(lid, 10, 64); err == nil {
			filters.ListingID = id
		}
	}
	if eid := c.Query("exchange_id"); eid != "" {
		if id, err := strconv.ParseUint(eid, 10, 64); err == nil {
			filters.ExchangeID = id
		}
	}
	results, err := h.marketService.ListOrders(bankID, filters)
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, results)
}

// GetOrder - GET /api/market/orders/:id
func (h *MarketHandler) GetOrder(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	orderID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid order id")
		return
	}
	result, err := h.marketService.GetOrder(bankID, orderID)
	if err != nil {
		middleware.ApiError(c, http.StatusNotFound, "not_found", err.Error())
		return
	}
	middleware.ApiSuccess(c, result)
}

// CancelOrder - DELETE /api/market/orders/:id
func (h *MarketHandler) CancelOrder(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	orderID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid order id")
		return
	}
	if err := h.marketService.CancelOrder(bankID, orderID); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"status": "cancelled"})
}
