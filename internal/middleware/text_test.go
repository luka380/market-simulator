package middleware

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestEscapedZeroBytesAreFound(t *testing.T) {
	for text, bad := range map[string]bool{
		`"\u0000"`: true, `"\\\u0000"`: true, `"\n\u0000"`: true, `"\u00e9\u0000"`: true, `"\u000\u0000"`: true,
		`"\\u0000"`: false, `"\\\\u0000"`: false, `"\u0001"`: false, `"u0000"`: false, `""`: false,
	} {
		if got := CheckJSON([]byte(text)) != nil; got != bad {
			t.Errorf("%s: found %v, want %v", text, got, bad)
		}
		for name, source := range map[string]io.Reader{"whole": strings.NewReader(text), "one byte at a time": iotest.OneByteReader(strings.NewReader(text))} {
			if _, err := io.ReadAll(&jsonBody{ReadCloser: io.NopCloser(source)}); errors.Is(err, errZeroByte) != bad {
				t.Errorf("%s, %s: %v", text, name, err)
			}
		}
	}
}
