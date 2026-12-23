package simulation

import (
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
)

func TestExchangeSession_DuringHours(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 12, 0, 0, 0, loc)
	if UntilClose(exch, now) <= 0 {
		t.Error("expected exchange to be open at 12:00 ET on Wednesday")
	}
}

func TestExchangeSession_BeforeOpen(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 8, 0, 0, 0, loc)
	if UntilClose(exch, now) > 0 {
		t.Error("expected exchange to be closed at 08:00 ET")
	}
}

func TestExchangeSession_AfterClose(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 17, 0, 0, 0, loc)
	if UntilClose(exch, now) > 0 {
		t.Error("expected exchange to be closed at 17:00 ET")
	}
}

func TestExchangeSession_Weekend(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 11, 12, 0, 0, 0, loc)
	if UntilClose(exch, now) > 0 {
		t.Error("expected exchange to be closed on Saturday")
	}
}

func TestExchangeSession_ExactOpen(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "Asia/Tokyo",
		OpenTime:  "09:00",
		CloseTime: "15:00",
	}
	loc, _ := time.LoadLocation("Asia/Tokyo")
	now := time.Date(2026, 4, 8, 9, 0, 0, 0, loc)
	if UntilClose(exch, now) <= 0 {
		t.Error("expected exchange to be open at exactly 09:00 JST")
	}
}

func TestExchangeSession_ExactClose(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "Asia/Tokyo",
		OpenTime:  "09:00",
		CloseTime: "15:00",
	}
	loc, _ := time.LoadLocation("Asia/Tokyo")
	now := time.Date(2026, 4, 8, 15, 0, 0, 0, loc)
	if UntilClose(exch, now) > 0 {
		t.Error("expected exchange to be closed at exactly 15:00 JST (close time)")
	}
}

func TestParseTimeToMinutes(t *testing.T) {
	tests := []struct {
		input    string
		expected int
	}{
		{"09:30", 570},
		{"16:00", 960},
		{"00:00", 0},
		{"23:59", 1439},
		{"bad", -1},
	}
	for _, tt := range tests {
		got := parseTimeToMinutes(tt.input)
		if got != tt.expected {
			t.Errorf("parseTimeToMinutes(%q) = %d, want %d", tt.input, got, tt.expected)
		}
	}
}

func TestUntilCloseCountsDownToTheLocalClosingTime(t *testing.T) {
	exch := &model.StockExchange{TimeZone: "America/New_York", OpenTime: "09:30", CloseTime: "16:00"}
	noon := time.Date(2026, 4, 8, 16, 0, 0, 0, time.UTC) // 12:00 in New York
	if got := UntilClose(exch, noon); got != 4*time.Hour {
		t.Errorf("at noon: %s left, want 4h", got)
	}
	if got := UntilClose(exch, noon.Add(3*time.Hour+59*time.Minute)); got != time.Minute {
		t.Errorf("just before the end: %s left, want 1m", got)
	}
}
