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

// lastPoint is the price of a listing in the price history.
type lastPoint struct {
	price   float64
	written time.Time
	seen    time.Time // the last time that the price was the same, not written
}

// pricePoints describes the listings over the time since the previous call: the
// latest price, and the extremes and volume of the trades in between. Most
// listings do not change in most ticks. Those get only one point per hour of the
// market clock, so that every candle of an hour or more exists.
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

	var points []influx.PricePoint
	for _, l := range listings {
		p := influx.PricePoint{ListingID: l.ID, Price: l.Price.InexactFloat64(), Timestamp: now}
		p.High, p.Low = p.Price, p.Price
		a, traded := recent[l.ID]
		last, known := s.lastPoints[l.ID]
		if known && !traded && p.Price == last.price && now.Truncate(time.Hour).Equal(last.written.Truncate(time.Hour)) {
			last.seen = now
			s.lastPoints[l.ID] = last
			continue
		}
		if known && !last.seen.IsZero() && p.Price != last.price {
			// The price held until now, and a candle has to open with it.
			points = append(points, influx.PricePoint{ListingID: l.ID, Price: last.price, High: last.price, Low: last.price, Timestamp: last.seen})
		}
		s.lastPoints[l.ID] = lastPoint{price: p.Price, written: now}
		if traded {
			p.High, p.Low, p.Volume = max(p.Price, a.High.InexactFloat64()), min(p.Price, a.Low.InexactFloat64()), a.Volume
		}
		points = append(points, p)
	}
	return points, nil
}
