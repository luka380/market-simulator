// Package clock provides the market's own time. It decides which trading day it
// is, whether an exchange is open and when a contract expires. It can run faster
// than real time, so that months can be watched in minutes.
package clock

import (
	"sync"
	"time"
)

// Clock is a time that started at a given moment and runs at a constant speed.
type Clock struct {
	mu     sync.Mutex
	market time.Time // the time it showed last
	real   time.Time // when that was
	speed  int
}

// New returns a clock that shows start now. During each real second, speed
// seconds pass on it.
func New(start time.Time, speed int) *Clock {
	return &Clock{market: start.UTC(), real: time.Now(), speed: speed}
}

// Now returns the market time in UTC.
func (c *Clock) Now() time.Time {
	return c.at(time.Now())
}

// at moves the clock forward from its last reading. Counting from the start
// would overflow a time.Duration after a day at the highest speed.
func (c *Clock) at(real time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elapsed := real.Sub(c.real); elapsed > 0 {
		c.market = c.market.Add(elapsed * time.Duration(c.speed))
		c.real = real
	}
	return c.market
}

// Resume returns the time at which the clock of a restarted market should begin:
// the real time, or the last market time if that is later. A market that ran fast
// is ahead of real time, and its time must never go back.
func Resume(last string) time.Time {
	now := time.Now().UTC()
	if t, err := time.Parse(time.RFC3339, last); err == nil && t.After(now) {
		return t
	}
	return now
}
