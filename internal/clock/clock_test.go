package clock

import (
	"testing"
	"time"
)

func TestClockRunsAtItsSpeed(t *testing.T) {
	start := time.Date(2026, 3, 1, 23, 59, 0, 0, time.UTC)
	for speed, want := range map[int]time.Time{
		1:     start.Add(30 * time.Second),
		86400: start.AddDate(0, 0, 30),
	} {
		c := New(start, speed)
		began := c.real
		c.at(began.Add(10 * time.Second)) // reading it in between changes nothing
		if got := c.at(began.Add(30 * time.Second)); !got.Equal(want) {
			t.Errorf("speed %d: 30 seconds later it is %s, want %s", speed, got, want)
		}
	}
	if now := New(start, 1).Now(); now.Before(start) || now.After(start.Add(time.Minute)) {
		t.Errorf("a new clock shows %s, want about %s", now, start)
	}
}

func TestFastClockCanRunForYears(t *testing.T) {
	c := New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 86400) // a day per second
	began := c.real
	for hour := range 24 * 30 {
		c.at(began.Add(time.Duration(hour) * time.Hour))
	}
	if days := c.market.Sub(time.Date(8900, 1, 1, 0, 0, 0, 0, time.UTC)); days < 0 {
		t.Errorf("after a real month it is %s", c.market)
	}
}

func TestClockNeverGoesBackAfterARestart(t *testing.T) {
	ahead := time.Now().UTC().AddDate(1, 0, 0).Truncate(time.Second)
	if got := Resume(ahead.Format(time.RFC3339)); !got.Equal(ahead) {
		t.Errorf("resumed at %s, want %s", got, ahead)
	}
	for _, last := range []string{"", "broken", time.Now().AddDate(-1, 0, 0).Format(time.RFC3339)} {
		if got := Resume(last); time.Since(got).Abs() > time.Minute {
			t.Errorf("after %q resumed at %s, want the real time", last, got)
		}
	}
}
