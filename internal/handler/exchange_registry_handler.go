package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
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

// externalAddress is where an external exchange can be reached. If it has a
// WebSocket address, that is preferred.
type externalAddress struct {
	Name         string  `json:"name" binding:"required"`
	BaseURL      string  `json:"base_url" binding:"required"`
	WebSocketURL *string `json:"websocket_url"`
}

// read decodes the body into request, which contains a. It answers with an error
// and returns false if the request is not valid.
func (a *externalAddress) read(c *gin.Context, request any) bool {
	problem := ""
	if err := c.ShouldBindJSON(request); err != nil {
		problem = err.Error()
	} else if a.BaseURL = strings.TrimRight(a.BaseURL, "/"); !protocol.IsHTTPURL(a.BaseURL) {
		problem = "base_url must be an http or https address"
	} else if a.WebSocketURL != nil && !protocol.IsWebSocketURL(*a.WebSocketURL) {
		problem = "websocket_url must be a ws or wss address"
	}
	if problem != "" {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", problem)
	}
	return problem == ""
}

// RegisterExternal handles POST /api/exchanges/register-external
// Auth required (bank API key from context).
func (h *ExchangeRegistryHandler) RegisterExternal(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)

	var req externalAddress
	if !req.read(c, &req) {
		return
	}

	protocolKey, err := generateProtocolKey()
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to generate protocol key")
		return
	}

	ext := &model.ExternalExchange{
		Name:         req.Name,
		BaseURL:      req.BaseURL,
		Source:       "bank",
		BankID:       &bankID,
		ProtocolKey:  protocolKey,
		Active:       true,
		WebSocketURL: req.WebSocketURL,
	}

	if err := h.extExchRepo.Create(ext); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "create_failed", "could not store the exchange; base_url may already be registered")
		return
	}

	c.JSON(http.StatusCreated, gin.H{"data": ext})
}

// AdminAddExternal handles POST /api/admin/exchanges/add-external
// Auth required.
func (h *ExchangeRegistryHandler) AdminAddExternal(c *gin.Context) {
	var req struct {
		externalAddress
		ProtocolKey string `json:"protocol_key"`
	}
	if !req.read(c, &req) {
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
		Name:         req.Name,
		BaseURL:      req.BaseURL,
		Source:       "manual",
		ProtocolKey:  protocolKey,
		Active:       true,
		WebSocketURL: req.WebSocketURL,
	}

	if err := h.extExchRepo.Create(ext); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "create_failed", "could not store the exchange; base_url may already be registered")
		return
	}

	c.JSON(http.StatusCreated, gin.H{"data": ext})
}

// DeactivateExternal handles DELETE /api/exchanges/external/:id
// A bank can deactivate only exchanges that it registered.
func (h *ExchangeRegistryHandler) DeactivateExternal(c *gin.Context) {
	bankID := c.MustGet("bank_id").(uint64)
	h.deactivate(c, &bankID)
}

// AdminDeactivateExternal handles DELETE /api/admin/exchanges/external/:id
func (h *ExchangeRegistryHandler) AdminDeactivateExternal(c *gin.Context) {
	h.deactivate(c, nil)
}

func (h *ExchangeRegistryHandler) deactivate(c *gin.Context, bankID *uint64) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "invalid id")
		return
	}

	err = h.extExchRepo.Deactivate(id, bankID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		middleware.ApiError(c, http.StatusNotFound, "not_found", "external exchange not found")
		return
	}
	if err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "deactivate_failed", "failed to deactivate the exchange")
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
		Active bool   `json:"active"` // always true: inactive ones are left out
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
				Active: true,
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
				Active: e.Active,
			})
		}
	}

	if result == nil {
		result = []discoveredExchange{}
	}

	middleware.ApiSuccess(c, result)
}
