package simulation

import (
	"time"

	"github.com/market-simulator/internal/influx"
	"github.com/market-simulator/internal/model"
)

type PriceWriter struct {
	influxClient *influx.Client
}

func NewPriceWriter(influxClient *influx.Client) *PriceWriter {
	return &PriceWriter{influxClient: influxClient}
}

func (pw *PriceWriter) WritePriceSnapshot(listing *model.Listing) {
	if pw == nil || pw.influxClient == nil {
		return // graceful degradation if no InfluxDB
	}
	price, _ := listing.Price.Float64()
	high, _ := listing.High.Float64()
	low, _ := listing.Low.Float64()
	_ = pw.influxClient.WritePrice(listing.ID, price, high, low, listing.Volume, time.Now())
}
