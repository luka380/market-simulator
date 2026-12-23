package middleware

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// maxPerPage limits how many rows one request can ask for.
const maxPerPage = 500

// Page reads the page and per_page parameters of a list request.
func Page(c *gin.Context) (page, perPage int) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 1_000_000 {
		page = 1
	}
	perPage, err = strconv.Atoi(c.DefaultQuery("per_page", "20"))
	if err != nil || perPage < 1 {
		perPage = 20
	}
	return page, min(perPage, maxPerPage)
}
