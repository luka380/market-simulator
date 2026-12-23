package middleware

import (
	"crypto/subtle"

	"github.com/gin-gonic/gin"
)

// AdminAuth lets through only requests that carry the operator's key. Bank keys
// are not enough, because anyone can register a bank.
func AdminAuth(adminKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("X-Admin-Key")
		if adminKey == "" || subtle.ConstantTimeCompare([]byte(key), []byte(adminKey)) != 1 {
			ApiError(c, 401, "unauthorized", "missing or invalid X-Admin-Key header")
			c.Abort()
			return
		}
		c.Next()
	}
}
