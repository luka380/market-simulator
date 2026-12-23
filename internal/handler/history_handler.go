package handler

import (
	"errors"
	"log"
	"net/http"
	"strconv"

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
