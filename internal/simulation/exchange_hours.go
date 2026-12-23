package simulation

import (
	"strconv"
	"strings"
	"time"

	"github.com/market-simulator/internal/model"
)

// UntilClose returns how long the current trading session of an exchange still
// lasts, or zero if the exchange is closed. Sessions follow its time zone and
// opening hours. There are none on Saturday and Sunday. An exchange whose hours
// cannot be read is open until midnight UTC.
func UntilClose(exchange *model.StockExchange, now time.Time) time.Duration {
	open, closes := parseTimeToMinutes(exchange.OpenTime), parseTimeToMinutes(exchange.CloseTime)
	loc, err := time.LoadLocation(exchange.TimeZone)
	if err != nil || open < 0 || closes < 0 {
		return now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
	}
	local := now.In(loc)
	if weekday := local.Weekday(); weekday == time.Saturday || weekday == time.Sunday {
		return 0
	}
	at := func(minutes int) time.Time {
		return time.Date(local.Year(), local.Month(), local.Day(), 0, minutes, 0, 0, loc)
	}
	if local.Before(at(open)) {
		return 0
	}
	return max(at(closes).Sub(local), 0)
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
