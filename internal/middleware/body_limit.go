package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// BodyLimit makes reading a request body fail after the given number of bytes.
func BodyLimit(bytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bytes)
		c.Next()
	}
}
