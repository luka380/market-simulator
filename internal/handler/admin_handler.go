package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/service"
)

type AdminHandler struct {
	adminSvc *service.AdminService
}

func NewAdminHandler(adminSvc *service.AdminService) *AdminHandler {
	return &AdminHandler{adminSvc: adminSvc}
}

func (h *AdminHandler) ToggleHours(c *gin.Context) {
	enabled, err := h.adminSvc.ToggleExchangeHours()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"exchange_hours_enabled": enabled})
}

func (h *AdminHandler) SetSpeed(c *gin.Context) {
	var req struct {
		TickSeconds int `json:"tick_seconds" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if err := h.adminSvc.SetSimulationSpeed(req.TickSeconds); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"tick_seconds": req.TickSeconds})
}

func (h *AdminHandler) ListAgents(c *gin.Context) {
	agents, err := h.adminSvc.ListAgents()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, agents)
}

func (h *AdminHandler) GetStats(c *gin.Context) {
	stats, err := h.adminSvc.GetStats()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, stats)
}

func (h *AdminHandler) GetFastMode(c *gin.Context) {
	multiplier, err := h.adminSvc.GetFastMode()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"fast_mode_multiplier": multiplier})
}

func (h *AdminHandler) SetFastMode(c *gin.Context) {
	var req struct {
		Multiplier float64 `json:"multiplier" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if err := h.adminSvc.SetFastMode(req.Multiplier); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, gin.H{"fast_mode_multiplier": req.Multiplier})
}

func (h *AdminHandler) GetExternalTrading(c *gin.Context) {
	cfg, err := h.adminSvc.GetExternalTrading()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, cfg)
}

func (h *AdminHandler) SetExternalTrading(c *gin.Context) {
	var req struct {
		BuyEnabled  *bool `json:"buy_enabled" binding:"required"`
		SellEnabled *bool `json:"sell_enabled" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	cfg := &service.ExternalTradingConfig{BuyEnabled: *req.BuyEnabled, SellEnabled: *req.SellEnabled}
	if err := h.adminSvc.SetExternalTrading(cfg); err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, cfg)
}

func (h *AdminHandler) CheckConservation(c *gin.Context) {
	report, err := h.adminSvc.CheckConservation()
	if errors.Is(err, service.ErrMarketNotReady) {
		middleware.ApiError(c, http.StatusServiceUnavailable, "not_ready", err.Error())
		return
	}
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	middleware.ApiSuccess(c, report)
}
