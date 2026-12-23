package influx

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/api"
	"github.com/influxdata/influxdb-client-go/v2/api/write"
)

// PricePoint represents a single price event to be written to InfluxDB.
type PricePoint struct {
	ListingID uint64
	Price     float64
	High      float64
	Low       float64
	Volume    int64
	Timestamp time.Time
}

// CandlePoint represents an OHLCV candle returned from a candle query.
type CandlePoint struct {
	Open      float64   `json:"open"`
	High      float64   `json:"high"`
	Low       float64   `json:"low"`
	Close     float64   `json:"close"`
	Volume    int64     `json:"volume"`
	Timestamp time.Time `json:"timestamp"`
}

// rawPoint is an unexported intermediate type for query results.
type rawPoint struct {
	ts     time.Time
	price  float64
	high   float64
	low    float64
	volume int64
}

// Client is a thin wrapper around the InfluxDB 2.x Go client.
type Client struct {
	client   influxdb2.Client
	writeAPI api.WriteAPIBlocking
	queryAPI api.QueryAPI
	bucket   string
	org      string
}

// NewClient creates a new InfluxDB client using the provided connection parameters.
func NewClient(url, token, org, bucket string) *Client {
	client := influxdb2.NewClient(url, token)
	return &Client{
		client:   client,
		writeAPI: client.WriteAPIBlocking(org, bucket),
		queryAPI: client.QueryAPI(org),
		bucket:   bucket,
		org:      org,
	}
}

// Close releases resources held by the underlying InfluxDB client.
func (c *Client) Close() {
	c.client.Close()
}

// WriteBatch writes multiple PricePoints to InfluxDB using batched line protocol.
// Points are collected into influxdb2 points and written in a single blocking call.
func (c *Client) WriteBatch(points []PricePoint) error {
	if len(points) == 0 {
		return nil
	}

	// Batch into chunks of 5000 to avoid oversized requests
	const batchSize = 5000
	for start := 0; start < len(points); start += batchSize {
		end := start + batchSize
		if end > len(points) {
			end = len(points)
		}

		batch := make([]*write.Point, 0, end-start)
		for _, pt := range points[start:end] {
			p := influxdb2.NewPointWithMeasurement("security_price").
				AddTag("listing_id", fmt.Sprintf("%d", pt.ListingID)).
				AddField("price", pt.Price).
				AddField("high", pt.High).
				AddField("low", pt.Low).
				AddField("volume", pt.Volume).
				SetTime(pt.Timestamp)
			batch = append(batch, p)
		}
		if err := c.writeAPI.WritePoint(context.Background(), batch...); err != nil {
			return err
		}
	}
	return nil
}

// ListingsWithHistory returns the listings that have price points in a period.
func (c *Client) ListingsWithHistory(from, to time.Time) (map[uint64]bool, error) {
	query := fmt.Sprintf(`import "influxdata/influxdb/schema"
schema.tagValues(bucket: %q, tag: "listing_id", start: %s, stop: %s)`,
		c.bucket, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	result, err := c.queryAPI.Query(context.Background(), query)
	if err != nil {
		return nil, fmt.Errorf("influx query: %w", err)
	}
	listings := make(map[uint64]bool)
	for result.Next() {
		text, _ := result.Record().Value().(string)
		if id, err := strconv.ParseUint(text, 10, 64); err == nil {
			listings[id] = true
		}
	}
	return listings, result.Err()
}

// QueryCandles queries raw price points from InfluxDB for the given listing and
// time range, then groups them into OHLCV candles by the specified interval in Go.
//
// Supported interval values: "1m", "5m", "15m", "1h", "4h", "1d".
func (c *Client) QueryCandles(listingID uint64, interval string, from, to time.Time) ([]CandlePoint, error) {
	query := fmt.Sprintf(
		`from(bucket: "%s")
        |> range(start: %s, stop: %s)
        |> filter(fn: (r) => r._measurement == "security_price" and r.listing_id == "%d")
        |> pivot(rowKey: ["_time"], columnKey: ["_field"], valueColumn: "_value")
        |> sort(columns: ["_time"])`,
		c.bucket,
		from.UTC().Format(time.RFC3339),
		to.UTC().Format(time.RFC3339),
		listingID,
	)

	result, err := c.queryAPI.Query(context.Background(), query)
	if err != nil {
		return nil, fmt.Errorf("influx query: %w", err)
	}

	intervalDur, err := ParseInterval(interval)
	if err != nil {
		return nil, err
	}

	var raw []rawPoint
	for result.Next() {
		record := result.Record()
		rp := rawPoint{ts: record.Time()}
		if v, ok := record.ValueByKey("price").(float64); ok {
			rp.price = v
		}
		if v, ok := record.ValueByKey("high").(float64); ok {
			rp.high = v
		}
		if v, ok := record.ValueByKey("low").(float64); ok {
			rp.low = v
		}
		if v, ok := record.ValueByKey("volume").(int64); ok {
			rp.volume = v
		}
		raw = append(raw, rp)
	}
	if result.Err() != nil {
		return nil, result.Err()
	}

	return bucketCandles(raw, from, intervalDur), nil
}

// ParseInterval converts a human-readable interval string to a time.Duration.
func ParseInterval(interval string) (time.Duration, error) {
	switch interval {
	case "1m":
		return time.Minute, nil
	case "5m":
		return 5 * time.Minute, nil
	case "15m":
		return 15 * time.Minute, nil
	case "1h":
		return time.Hour, nil
	case "4h":
		return 4 * time.Hour, nil
	case "1d":
		return 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unsupported interval: %s", interval)
	}
}

// bucketCandles groups raw price points into OHLCV candles aligned to interval
// boundaries starting from `from`. Points are assumed to be in chronological order.
func bucketCandles(raw []rawPoint, from time.Time, interval time.Duration) []CandlePoint {
	if len(raw) == 0 {
		return nil
	}

	type bucket struct {
		open   float64
		high   float64
		low    float64
		close  float64
		volume int64
	}

	buckets := make(map[int64]*bucket)
	var bucketOrder []int64
	seen := make(map[int64]bool)

	for _, rp := range raw {
		offset := rp.ts.Sub(from)
		if offset < 0 {
			continue
		}
		key := int64(offset / interval)

		if !seen[key] {
			seen[key] = true
			bucketOrder = append(bucketOrder, key)
			buckets[key] = &bucket{
				open:   rp.price,
				high:   rp.high,
				low:    rp.low,
				close:  rp.price,
				volume: rp.volume,
			}
		} else {
			b := buckets[key]
			b.high = math.Max(b.high, rp.high)
			b.low = math.Min(b.low, rp.low)
			b.close = rp.price
			b.volume += rp.volume
		}
	}

	candles := make([]CandlePoint, 0, len(bucketOrder))
	for _, key := range bucketOrder {
		b := buckets[key]
		ts := from.Add(time.Duration(key) * interval)
		candles = append(candles, CandlePoint{
			Open:      b.open,
			High:      b.high,
			Low:       b.low,
			Close:     b.close,
			Volume:    b.volume,
			Timestamp: ts,
		})
	}
	return candles
}
