package middleware

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// errZeroByte refuses text that PostgreSQL cannot store.
var errZeroByte = errors.New("text must not contain a zero byte")

// StorableText refuses requests with text that PostgreSQL cannot store: a zero
// byte anywhere, or something other than UTF-8 in the address. In a JSON body the
// decoder replaces invalid UTF-8 itself.
func StorableText() gin.HandlerFunc {
	return func(c *gin.Context) {
		text := []string{c.Request.URL.Path}
		for name, values := range c.Request.URL.Query() {
			text = append(append(text, name), values...)
		}
		for _, t := range text {
			if !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
				ApiError(c, http.StatusBadRequest, "validation_error", "the address must be UTF-8 without a zero byte")
				c.Abort()
				return
			}
		}
		c.Request.Body = &jsonBody{ReadCloser: c.Request.Body}
		c.Next()
	}
}

// jsonBody makes reading a body fail where its JSON has an escaped zero byte.
type jsonBody struct {
	io.ReadCloser
	scan zeroScanner
}

func (b *jsonBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if i := b.scan.find(p[:n]); i >= 0 {
		return i, errZeroByte
	}
	return n, err
}

// CheckJSON returns an error if a JSON text has an escaped zero byte.
func CheckJSON(text []byte) error {
	if new(zeroScanner).find(text) >= 0 {
		return errZeroByte
	}
	return nil
}

const escapedZero = `\u0000`

// zeroScanner looks for an escaped zero byte in JSON that arrives in pieces. It
// holds how much of the escape sequence it has just seen.
type zeroScanner int

// find returns the position of the last character of the escape sequence, or -1.
func (s *zeroScanner) find(piece []byte) int {
	for i, b := range piece {
		switch {
		case b == escapedZero[*s]:
			if *s++; int(*s) == len(escapedZero) {
				*s = 0
				return i
			}
		case *s != 1 && b == '\\':
			*s = 1
		default: // also after a backslash that escapes another character
			*s = 0
		}
	}
	return -1
}
