package simulation

import (
	"log"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
)

// PriceWriter stores price points in InfluxDB. Without a client it does nothing.
type PriceWriter struct {
	influxClient *influx.Client
}

func NewPriceWriter(influxClient *influx.Client) *PriceWriter {
	return &PriceWriter{influxClient: influxClient}
}

// Write stores the points of one tick. Losing them leaves a gap in the price
// history but does not stop the market.
func (pw *PriceWriter) Write(points []influx.PricePoint) {
	if pw.influxClient == nil {
		return
	}
	if err := pw.influxClient.WriteBatch(points); err != nil {
		log.Printf("WARN: write price history: %v", err)
	}
}

// pricePoints describes every listing over the time since the previous call:
// its latest price, and the extremes and volume of the trades in between.
func (s *SimulationLoop) pricePoints(listings []model.Listing, now time.Time) ([]influx.PricePoint, error) {
	var lastID uint64
	if err := s.db.Model(&model.Trade{}).Select("COALESCE(MAX(id), 0)").Scan(&lastID).Error; err != nil {
		return nil, err
	}
	type activity struct {
		ListingID uint64
		High, Low decimal.Decimal
		Volume    int64
	}
	recent := make(map[uint64]activity)
	if s.priceHistoryStarted {
		var rows []activity
		if err := s.db.Model(&model.Trade{}).
			Select("listing_id, MAX(price) AS high, MIN(price) AS low, SUM(quantity) AS volume").
			Where("id > ? AND id <= ?", s.lastTradeID, lastID).
			Group("listing_id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			recent[row.ListingID] = row
		}
	}
	s.lastTradeID, s.priceHistoryStarted = lastID, true

	points := make([]influx.PricePoint, 0, len(listings))
	for _, l := range listings {
		p := influx.PricePoint{ListingID: l.ID, Price: l.Price.InexactFloat64(), Timestamp: now}
		p.High, p.Low = p.Price, p.Price
		if a, ok := recent[l.ID]; ok {
			p.High, p.Low, p.Volume = max(p.Price, a.High.InexactFloat64()), min(p.Price, a.Low.InexactFloat64()), a.Volume
		}
		points = append(points, p)
	}
	return points, nil
}
