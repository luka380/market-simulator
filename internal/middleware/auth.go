package middleware

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/market-simulator/internal/model"
)

// BankFinder returns the bank that owns an API key.
type BankFinder interface {
	FindByAPIKey(key string) (*model.Bank, error)
}

// APIKeyAuth identifies the calling bank by its API key. Exchanges speaking the
// inter-exchange protocol send the same key as X-Protocol-Key.
//
// Requests with a valid key count towards the limit of that bank, so banks
// behind one address do not share a limit. All others count per address.
func APIKeyAuth(banks BankFinder, limiter *RateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		reject := func(message string) {
			if limiter.allow(c, ipClient(c)) {
				ApiError(c, 401, "unauthorized", message)
				c.Abort()
			}
		}
		key := c.GetHeader("X-API-Key")
		if key == "" {
			key = c.GetHeader("X-Protocol-Key")
		}
		if key == "" {
			reject("missing X-API-Key or X-Protocol-Key header")
			return
		}
		bank, err := banks.FindByAPIKey(key)
		if err != nil {
			reject("invalid API key")
			return
		}
		if !limiter.allow(c, "bank:"+strconv.FormatUint(bank.ID, 10)) {
			return
		}
		c.Set("bank_id", bank.ID)
		c.Set("bank", bank)
		c.Next()
	}
}
