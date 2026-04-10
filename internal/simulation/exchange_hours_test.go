package simulation

import (
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
)

func TestIsExchangeOpen_DuringHours(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 12, 0, 0, 0, loc)
	if !IsExchangeOpen(exch, now) {
		t.Error("expected exchange to be open at 12:00 ET on Wednesday")
	}
}

func TestIsExchangeOpen_BeforeOpen(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 8, 0, 0, 0, loc)
	if IsExchangeOpen(exch, now) {
		t.Error("expected exchange to be closed at 08:00 ET")
	}
}

func TestIsExchangeOpen_AfterClose(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 8, 17, 0, 0, 0, loc)
	if IsExchangeOpen(exch, now) {
		t.Error("expected exchange to be closed at 17:00 ET")
	}
}

func TestIsExchangeOpen_Weekend(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "America/New_York",
		OpenTime:  "09:30",
		CloseTime: "16:00",
	}
	loc, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 4, 11, 12, 0, 0, 0, loc)
	if IsExchangeOpen(exch, now) {
		t.Error("expected exchange to be closed on Saturday")
	}
}

func TestIsExchangeOpen_ExactOpen(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "Asia/Tokyo",
		OpenTime:  "09:00",
		CloseTime: "15:00",
	}
	loc, _ := time.LoadLocation("Asia/Tokyo")
	now := time.Date(2026, 4, 8, 9, 0, 0, 0, loc)
	if !IsExchangeOpen(exch, now) {
		t.Error("expected exchange to be open at exactly 09:00 JST")
	}
}

func TestIsExchangeOpen_ExactClose(t *testing.T) {
	exch := &model.StockExchange{
		TimeZone:  "Asia/Tokyo",
		OpenTime:  "09:00",
		CloseTime: "15:00",
	}
	loc, _ := time.LoadLocation("Asia/Tokyo")
	now := time.Date(2026, 4, 8, 15, 0, 0, 0, loc)
	if IsExchangeOpen(exch, now) {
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
