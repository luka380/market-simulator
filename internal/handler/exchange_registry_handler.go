package handler

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type ExchangeRegistryHandler struct {
	extExchRepo *repository.ExternalExchangeRepository
	exchRepo    *repository.ExchangeRepository
	selfBaseURL string
}

func NewExchangeRegistryHandler(
	extExchRepo *repository.ExternalExchangeRepository,
	exchRepo *repository.ExchangeRepository,
	selfBaseURL string,
) *ExchangeRegistryHandler {
	return &ExchangeRegistryHandler{
		extExchRepo: extExchRepo,
		exchRepo:    exchRepo,
		selfBaseURL: selfBaseURL,
	}
}

// generateProtocolKey creates a new protocol key: "dep_" + 32 random hex bytes.
func generateProtocolKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "dep_" + hex.EncodeToString(b), nil
}

// RegisterExternal handles POST /api/exchanges/register-external
// Auth required (bank API key from context).
func (h *ExchangeRegistryHandler) RegisterExternal(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)

	var req struct {
		Name    string `json:"name" binding:"required"`
		BaseURL string `json:"base_url" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	protocolKey, err := generateProtocolKey()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to generate protocol key")
		return
	}

	ext := &model.ExternalExchange{
		Name:        req.Name,
		BaseURL:     req.BaseURL,
		Source:      "bank",
		BankID:      &bankID,
		ProtocolKey: protocolKey,
		Active:      true,
	}

	if err := h.extExchRepo.Create(ext); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "create_failed", err.Error())
		return
	}

	c.JSON(http.StatusCreated, gin.H{"data": ext})
}

// AdminAddExternal handles POST /api/admin/exchanges/add-external
// Auth required.
func (h *ExchangeRegistryHandler) AdminAddExternal(c *gin.Context) {
	var req struct {
		Name        string `json:"name" binding:"required"`
		BaseURL     string `json:"base_url" binding:"required"`
		ProtocolKey string `json:"protocol_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	protocolKey := req.ProtocolKey
	if protocolKey == "" {
		var err error
		protocolKey, err = generateProtocolKey()
		if err != nil {
			middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to generate protocol key")
			return
		}
	}

	ext := &model.ExternalExchange{
		Name:        req.Name,
		BaseURL:     req.BaseURL,
		Source:      "manual",
		ProtocolKey: protocolKey,
		Active:      true,
	}

	if err := h.extExchRepo.Create(ext); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "create_failed", err.Error())
		return
	}

	c.JSON(http.StatusCreated, gin.H{"data": ext})
}

// DeactivateExternal handles DELETE /api/exchanges/external/:id
func (h *ExchangeRegistryHandler) DeactivateExternal(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid id")
		return
	}

	if err := h.extExchRepo.Deactivate(id); err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "deactivate_failed", err.Error())
		return
	}

	middleware.ApiSuccess(c, gin.H{"status": "deactivated"})
}

// DiscoverExchanges handles GET /api/exchanges
// Accepts ?source= filter: simulated, external, bank, manual
// Merges simulated exchanges (from StockExchange table) with external exchanges (from ExternalExchange table).
func (h *ExchangeRegistryHandler) DiscoverExchanges(c *gin.Context) {
	source := c.Query("source")

	type discoveredExchange struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		URL    string `json:"url"`
		Source string `json:"source"`
	}

	var result []discoveredExchange

	// 1. Simulated exchanges
	if source == "" || source == "simulated" {
		exchanges, err := h.exchRepo.ListAll()
		if err != nil {
			middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch simulated exchanges")
			return
		}
		for _, e := range exchanges {
			result = append(result, discoveredExchange{
				ID:     fmt.Sprintf("sim-%d", e.ID),
				Name:   e.Name,
				URL:    fmt.Sprintf("%s/exchanges/%d/protocol", h.selfBaseURL, e.ID),
				Source: "simulated",
			})
		}
	}

	// 2. External exchanges
	if source == "" || source == "external" || source == "bank" || source == "manual" {
		var externals []model.ExternalExchange
		var err error

		if source == "bank" || source == "manual" {
			externals, err = h.extExchRepo.ListBySource(source)
		} else {
			externals, err = h.extExchRepo.ListActive()
		}

		if err != nil {
			middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to fetch external exchanges")
			return
		}

		for _, e := range externals {
			result = append(result, discoveredExchange{
				ID:     fmt.Sprintf("ext-%d", e.ID),
				Name:   e.Name,
				URL:    e.BaseURL,
				Source: e.Source,
			})
		}
	}

	if result == nil {
		result = []discoveredExchange{}
	}

	middleware.ApiSuccess(c, result)
}
