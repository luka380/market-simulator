package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/repository"
)

// APIKeyAuth identifies the calling bank by its API key. Exchanges speaking the
// inter-exchange protocol send the same key as X-Protocol-Key.
func APIKeyAuth(bankRepo *repository.BankRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("X-API-Key")
		if key == "" {
			key = c.GetHeader("X-Protocol-Key")
		}
		if key == "" {
			ApiError(c, 401, "unauthorized", "missing X-API-Key or X-Protocol-Key header")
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
