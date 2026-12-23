package middleware

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// maxPerPage limits how many rows one request can ask for.
const maxPerPage = 500

// Page reads the page and per_page parameters of a list request.
func Page(c *gin.Context) (page, perPage int) {
	page, _ = strconv.Atoi(c.Query("page"))
	perPage, _ = strconv.Atoi(c.Query("per_page"))
	return ValidPage(page, perPage)
}

// ValidPage replaces a missing or impossible page by the first one, and a
// missing size by 20.
func ValidPage(page, perPage int) (int, int) {
	if page < 1 || page > 1_000_000 {
		page = 1
	}
	if perPage < 1 {
		perPage = 20
	}
	return page, min(perPage, maxPerPage)
}
