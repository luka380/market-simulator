package simulation

import (
	"strconv"
	"strings"
	"time"

	"github.com/market-simulator/internal/model"
)

// IsExchangeOpen checks whether the given exchange is currently in its trading
// session based on its timezone, open_time, and close_time.
// Weekends (Saturday and Sunday) are always closed.
func IsExchangeOpen(exchange *model.StockExchange, now time.Time) bool {
	loc, err := time.LoadLocation(exchange.TimeZone)
	if err != nil {
		return true
	}
	localNow := now.In(loc)

	weekday := localNow.Weekday()
	if weekday == time.Saturday || weekday == time.Sunday {
		return false
	}

	openMinutes := parseTimeToMinutes(exchange.OpenTime)
	closeMinutes := parseTimeToMinutes(exchange.CloseTime)
	if openMinutes < 0 || closeMinutes < 0 {
		return true
	}

	currentMinutes := localNow.Hour()*60 + localNow.Minute()
	return currentMinutes >= openMinutes && currentMinutes < closeMinutes
}

// parseTimeToMinutes converts a "HH:MM" string to minutes since midnight.
// Returns -1 on parse failure.
func parseTimeToMinutes(t string) int {
	parts := strings.Split(t, ":")
	if len(parts) != 2 {
		return -1
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return -1
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return -1
	}
	return h*60 + m
}
