package middleware

import "github.com/gin-gonic/gin"

func ApiError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func ApiErrorWithDetails(c *gin.Context, status int, code, message string, details interface{}) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message, "details": details}})
}

func ApiSuccess(c *gin.Context, data interface{}) {
	c.JSON(200, gin.H{"data": data})
}

func ApiSuccessPaginated(c *gin.Context, data interface{}, page, perPage int, total int64) {
	c.JSON(200, gin.H{
		"data": data,
		"pagination": gin.H{
			"page":     page,
			"per_page": perPage,
			"total":    total,
		},
	})
}
