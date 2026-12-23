// Package clock provides the market's own time. It decides which trading day it
// is, whether an exchange is open and when a contract expires. It can run faster
// than real time, so that months can be watched in minutes.
package clock

import "time"

// Clock is a time that started at a given moment and runs at a constant speed.
type Clock struct {
	start   time.Time // market time at the beginning
	started time.Time // real time at the beginning
	speed   int
}

// New returns a clock that shows start now. During each real second, speed
// seconds pass on it.
func New(start time.Time, speed int) *Clock {
	return &Clock{start: start, started: time.Now(), speed: speed}
}

// Now returns the market time in UTC.
func (c *Clock) Now() time.Time {
	return c.at(time.Since(c.started))
}

func (c *Clock) at(elapsed time.Duration) time.Time {
	return c.start.Add(elapsed * time.Duration(c.speed)).UTC()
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
