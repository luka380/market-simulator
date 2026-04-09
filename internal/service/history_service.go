package service

import (
	"time"

	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type HistoryService struct {
	influxClient *influx.Client
	dailyRepo    *repository.ListingDailyPriceRepository
}

func NewHistoryService(influxClient *influx.Client, dailyRepo *repository.ListingDailyPriceRepository) *HistoryService {
	return &HistoryService{influxClient: influxClient, dailyRepo: dailyRepo}
}

func (s *HistoryService) GetCandles(listingID uint64, interval string, from, to time.Time) ([]influx.CandlePoint, error) {
	if s.influxClient == nil {
		return nil, nil
	}
	return s.influxClient.QueryCandles(listingID, interval, from, to)
}

func (s *HistoryService) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	return s.dailyRepo.ListByListing(listingID, days)
}
