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
		if got := New(start, speed).at(30 * time.Second); !got.Equal(want) {
			t.Errorf("speed %d: 30 seconds later it is %s, want %s", speed, got, want)
		}
	}
	if now := New(start, 1).Now(); now.Before(start) || now.After(start.Add(time.Minute)) {
		t.Errorf("a new clock shows %s, want about %s", now, start)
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
