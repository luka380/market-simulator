package handler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/service"
)

type HistoryHandler struct {
	historySvc *service.HistoryService
}

func NewHistoryHandler(historySvc *service.HistoryService) *HistoryHandler {
	return &HistoryHandler{historySvc: historySvc}
}

func (h *HistoryHandler) GetHistory(c *gin.Context) {
	listingID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid listing id")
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
		from = time.Now().AddDate(0, 0, -30) // default: last 30 days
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
