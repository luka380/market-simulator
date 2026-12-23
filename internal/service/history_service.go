package service

import (
	"time"

	"github.com/market-simulator/internal/influx"
)

type HistoryService struct {
	influxClient *influx.Client
}

func NewHistoryService(influxClient *influx.Client) *HistoryService {
	return &HistoryService{influxClient: influxClient}
}

func (s *HistoryService) GetCandles(listingID uint64, interval string, from, to time.Time) ([]influx.CandlePoint, error) {
	if s.influxClient == nil {
		return nil, nil
	}
	return s.influxClient.QueryCandles(listingID, interval, from, to)
}
