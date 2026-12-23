package protocol_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/testutil"
)

func newCachedExchange(t *testing.T) (*exchange, *miniredis.Miniredis) {
	server := miniredis.RunT(t)
	server.RequireAuth("secret")
	c := cache.New(server.Addr(), "secret")
	t.Cleanup(c.Close)
	return newExchangeWith(t, settings{callbacks: local, limit: 100_000, cache: c}), server
}

// get reads two values that the cache is responsible for.
func (x *exchange) get() (price, quantity string) {
	x.t.Helper()
	var listing struct{ Data struct{ Price string } }
	var book struct {
		Data struct {
			Asks []struct {
				Total int64 `json:"total_quantity"`
			}
		}
	}
	for path, into := range map[string]any{"/api/market/listings/1": &listing, "/exchanges/1/protocol/listings/1/orderbook": &book} {
		status, body := x.send("GET", path, "X-API-Key", x.bank.APIKey, "")
		if status != http.StatusOK {
			x.t.Fatalf("%s: %d %s", path, status, body)
		}
		if err := json.Unmarshal([]byte(body), into); err != nil {
			x.t.Fatal(err)
		}
	}
	return listing.Data.Price, fmt.Sprint(book.Data.Asks)
}

func TestCacheAnswersUntilSomethingChanges(t *testing.T) {
	x, server := newCachedExchange(t)
	x.quote("ask", "110", 5)
	x.get()
	if keys := server.Keys(); len(keys) != 3 {
		t.Fatalf("cached: %v, want a listing, a book and a bank", keys)
	}
	if strings.Contains(server.Dump(), x.bank.APIKey) {
		t.Error("the API key itself is stored")
	}
	// Changes behind the back of the engine show that the answers are cached.
	x.db.Exec("UPDATE listings SET price = 1")
	x.db.Exec("UPDATE order_book_entries SET remaining_quantity = 1")
	if price, asks := x.get(); price != "100" || asks != "[{5}]" {
		t.Errorf("not from the cache: price %s, asks %s", price, asks)
	}
	x.db.Exec("UPDATE order_book_entries SET remaining_quantity = 5")

	x.quote("ask", "110", 2) // changes the book
	if _, asks := x.get(); asks != "[{7}]" {
		t.Errorf("asks after another order: %s", asks)
	}
	x.quote("bid", "110", 7) // trades
	if price, asks := x.get(); price != "110" || asks != "[]" {
		t.Errorf("after a trade: price %s, asks %s", price, asks)
	}
	moved := x.listing
	moved.Price = testutil.Dec("95")
	if err := x.engine.SetPrices([]model.Listing{moved}); err != nil {
		t.Fatal(err)
	}
	if price, _ := x.get(); price != "95" {
		t.Errorf("after the end of a tick: price %s", price)
	}
	for _, key := range server.Keys() {
		if server.TTL(key) <= 0 {
			t.Errorf("%s never expires", key)
		}
	}
}

func TestServiceWorksWithoutItsCache(t *testing.T) {
	x, server := newCachedExchange(t)
	x.get()
	server.Close()
	x.quote("ask", "110", 5)
	x.db.Exec("UPDATE listings SET price = 42")
	if price, asks := x.get(); price != "42" || asks != "[{5}]" {
		t.Errorf("price %s, asks %s", price, asks)
	}
}

func TestUnknownKeysAreNotCached(t *testing.T) {
	x, server := newCachedExchange(t)
	if got := x.status("GET", "/api/banks/me", "X-API-Key", "ms_wrong", ""); got != http.StatusUnauthorized {
		t.Errorf("unknown key: %d", got)
	}
	if keys := server.Keys(); len(keys) != 0 {
		t.Errorf("cached: %v", keys)
	}
}
