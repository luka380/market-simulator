package service

import (
	"errors"
	"time"

	"github.com/market-simulator/internal/influx"
)

// ErrInvalidHistoryRequest marks an unusable interval or time range.
var ErrInvalidHistoryRequest = errors.New("invalid history request")

const defaultHistoryDays = 30

type HistoryService struct {
	influxClient *influx.Client
	now          func() time.Time // the market's time, in which prices are recorded
}

func NewHistoryService(influxClient *influx.Client, now func() time.Time) *HistoryService {
	return &HistoryService{influxClient: influxClient, now: now}
}

// GetCandles returns OHLCV candles. The bounds are RFC 3339 times as received
// from the client; empty ones mean the last 30 days and an empty interval
// means one hour.
func (s *HistoryService) GetCandles(listingID uint64, interval, fromText, toText string) ([]influx.CandlePoint, error) {
	if interval == "" {
		interval = "1h"
	}
	if _, err := influx.ParseInterval(interval); err != nil {
		return nil, &validationError{"interval must be 1m, 5m, 15m, 1h, 4h, or 1d", ErrInvalidHistoryRequest}
	}
	now := s.now()
	from, err := parseTime(fromText, now.AddDate(0, 0, -defaultHistoryDays))
	if err != nil {
		return nil, &validationError{"from must be RFC3339 format", ErrInvalidHistoryRequest}
	}
	to, err := parseTime(toText, now)
	if err != nil {
		return nil, &validationError{"to must be RFC3339 format", ErrInvalidHistoryRequest}
	}
	if !from.Before(to) {
		return nil, &validationError{"from must be before to", ErrInvalidHistoryRequest}
	}
	if s.influxClient == nil {
		return []influx.CandlePoint{}, nil
	}
	return s.influxClient.QueryCandles(listingID, interval, from, to)
}

func parseTime(text string, fallback time.Time) (time.Time, error) {
	if text == "" {
		return fallback, nil
	}
	return time.Parse(time.RFC3339, text)
}
