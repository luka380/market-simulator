package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestLimitCountsEachClientAndStartsAgain(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewRateLimiter(2)
	l.now = func() time.Time { return now }
	for i, want := range []time.Duration{0, 0, time.Minute, time.Minute} {
		if got := l.take("a"); got != want {
			t.Errorf("request %d: wait %s, want %s", i+1, got, want)
		}
	}
	if got := l.take("b"); got != 0 {
		t.Errorf("another client has to wait %s", got)
	}
	now = now.Add(59 * time.Second)
	if got := l.take("a"); got != time.Second {
		t.Errorf("after 59 seconds: wait %s, want 1s", got)
	}
	now = now.Add(time.Second)
	if got := l.take("a"); got != 0 {
		t.Errorf("after a minute: wait %s, want 0", got)
	}
	if len(l.counts) != 1 {
		t.Errorf("%d counts are kept, want only the current one", len(l.counts))
	}
}

func TestLimitHoldsForConcurrentRequests(t *testing.T) {
	l := NewRateLimiter(50)
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if l.take("a") == 0 {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if passed.Load() != 50 {
		t.Errorf("%d requests passed, want 50", passed.Load())
	}
}

func TestClientsAreToldApartByAddress(t *testing.T) {
	for _, tc := range []struct{ remote, want string }{
		{"203.0.113.7:1000", "ip:203.0.113.7"},
		{"[::ffff:203.0.113.7]:1000", "ip:203.0.113.7"},
		{"[2001:db8:1:2:3::4]:1000", "ip:2001:db8:1:2::/64"},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Request.RemoteAddr = tc.remote
		if got := ipClient(c); got != tc.want {
			t.Errorf("%s: client %q, want %q", tc.remote, got, tc.want)
		}
	}
}
