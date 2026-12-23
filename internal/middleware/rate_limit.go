package middleware

import (
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// RateLimiter counts requests per client and minute in memory. All counts
// start again together, so a client can send up to twice the limit around the
// change of a minute, and no count is kept for longer than that.
type RateLimiter struct {
	perMinute int
	now       func() time.Time

	mu     sync.Mutex
	start  time.Time
	counts map[string]int
}

func NewRateLimiter(perMinute int) *RateLimiter {
	return &RateLimiter{perMinute: perMinute, now: time.Now, counts: make(map[string]int)}
}

// take counts one request. It returns zero if the request is within the limit,
// and otherwise the time until the counts start again.
func (l *RateLimiter) take(client string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.start) >= time.Minute {
		l.start = now
		clear(l.counts)
	}
	if l.counts[client] >= l.perMinute {
		return l.start.Add(time.Minute).Sub(now)
	}
	l.counts[client]++
	return 0
}

// allow counts the request and answers it with 429 if the client is over the
// limit.
func (l *RateLimiter) allow(c *gin.Context, client string) bool {
	wait := l.take(client)
	if wait == 0 {
		return true
	}
	c.Header("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	ApiError(c, http.StatusTooManyRequests, "rate_limited", "too many requests, try again later")
	c.Abort()
	return false
}

// PerIP limits requests by address. It is for routes without a bank key; the
// others are counted per bank by APIKeyAuth.
func (l *RateLimiter) PerIP() gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.allow(c, ipClient(c)) {
			c.Next()
		}
	}
}

// ipClient names the client by its address. An IPv6 user usually owns a whole
// /64 network, so that counts as one client.
func ipClient(c *gin.Context) string {
	addr, err := netip.ParseAddr(c.ClientIP())
	if err != nil {
		return "ip:unknown"
	}
	if addr = addr.Unmap(); addr.Is6() {
		if network, err := addr.WithZone("").Prefix(64); err == nil {
			return "ip:" + network.String()
		}
	}
	return "ip:" + addr.String()
}
