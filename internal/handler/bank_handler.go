package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type BankHandler struct {
	bankRepo *repository.BankRepository
}

func NewBankHandler(bankRepo *repository.BankRepository) *BankHandler {
	return &BankHandler{bankRepo: bankRepo}
}

func generateAPIKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "ms_" + hex.EncodeToString(b)
}

// Register creates a bank with a generated API key. The response is the only
// place where the key ever appears.
func (h *BankHandler) Register(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" || len(req.Name) > 100 {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", "name is required and must not exceed 100 bytes")
		return
	}

	bank := &model.Bank{
		Name:   req.Name,
		APIKey: generateAPIKey(),
	}

	if err := h.bankRepo.Create(bank); err != nil {
		middleware.ApiError(c, http.StatusInternalServerError, "internal_error", "failed to register bank")
		return
	}

	middleware.ApiSuccess(c, bank)
}

// Me returns the currently authenticated bank.
func (h *BankHandler) Me(c *gin.Context) {
	bank, exists := c.Get("bank")
	if !exists {
		middleware.ApiError(c, http.StatusUnauthorized, "unauthorized", "bank not found in context")
		return
	}
	middleware.ApiSuccess(c, bank)
}
