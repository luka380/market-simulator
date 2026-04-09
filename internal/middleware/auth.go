package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/repository"
)

func APIKeyAuth(bankRepo *repository.BankRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("X-API-Key")
		if key == "" {
			ApiError(c, 401, "unauthorized", "missing X-API-Key header")
			c.Abort()
			return
		}
		bank, err := bankRepo.FindByAPIKey(key)
		if err != nil {
			ApiError(c, 401, "unauthorized", "invalid API key")
			c.Abort()
			return
		}
		c.Set("bank_id", bank.ID)
		c.Set("bank", bank)
		c.Next()
	}
}
