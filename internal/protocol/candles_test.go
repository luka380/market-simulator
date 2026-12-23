package protocol_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/market-simulator/internal/influx"
)

// fakeInflux answers candle queries with the points in their range.
func fakeInflux(t *testing.T, points map[time.Time]float64) *influx.Client {
	bounds := regexp.MustCompile(`start: ([^,]+), stop: ([^)]+)\)`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var query struct{ Query string }
		_ = json.Unmarshal(body, &query)
		match := bounds.FindStringSubmatch(query.Query)
		start, err1 := time.Parse(time.RFC3339, match[1])
		stop, err2 := time.Parse(time.RFC3339, match[2])
		if err := errors.Join(err1, err2); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/csv")
		fmt.Fprint(w, "#datatype,string,long,dateTime:RFC3339,double,double,double,long\n#group,false,false,false,false,false,false,false\n#default,_result,,,,,,\n,result,table,_time,price,high,low,volume\n")
		for at := start.Truncate(time.Minute); at.Before(stop); at = at.Add(time.Minute) {
			if price, ok := points[at]; ok && !at.Before(start) {
				fmt.Fprintf(w, ",,0,%s,%g,%g,%g,1\n", at.Format(time.RFC3339), price, price, price)
			}
		}
	}))
	t.Cleanup(srv.Close)
	client := influx.NewClient(srv.URL, "t", "o", "b")
	t.Cleanup(client.Close)
	return client
}

func TestCandlesFollowTheClock(t *testing.T) {
	day := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	points := map[time.Time]float64{}
	for m := range 48 * 60 {
		points[day.Add(time.Duration(m)*time.Minute)] = float64(m)
	}
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, influx: fakeInflux(t, points)})
	type candle struct {
		Open, Close float64
		Timestamp   time.Time
	}
	get := func(path, query string) (candles []candle) {
		t.Helper()
		code, body := x.send("GET", path+"/history?"+query, "X-API-Key", x.bank.APIKey, "")
		var answer struct{ Data []candle }
		if err := json.Unmarshal([]byte(body), &answer); err != nil || code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		return answer.Data
	}
	for _, path := range []string{"/api/market/listings/1", "/exchanges/1/protocol/listings/1"} {
		for interval, size := range map[string]time.Duration{"1m": time.Minute, "5m": 5 * time.Minute, "15m": 15 * time.Minute, "1h": time.Hour, "4h": 4 * time.Hour, "1d": 24 * time.Hour} {
			first := get(path, "interval="+interval+"&from=2026-03-02T09:17:31Z&to=2026-03-03T10:00:00Z")
			later := get(path, "interval="+interval+"&from=2026-03-02T09:17:34Z&to=2026-03-03T10:00:03Z")
			for i, c := range first {
				if !c.Timestamp.Equal(c.Timestamp.Truncate(size)) {
					t.Fatalf("%s: a candle begins at %s", interval, c.Timestamp)
				}
				if minute := c.Timestamp.Sub(day).Minutes(); c.Open != minute {
					t.Fatalf("%s: the candle at %s opens at %g, want %g", interval, c.Timestamp, c.Open, minute)
				}
				if i < len(first)-1 && later[i] != c { // the last one is still growing
					t.Fatalf("%s: three seconds later %+v became %+v", interval, c, later[i])
				}
			}
			if len(first) == 0 {
				t.Errorf("%s: no candles", interval)
			}
		}
	}
	// Without a range the answer covers whole candles too, whenever it is asked for.
	recent := time.Now().UTC().Truncate(time.Minute).Add(-90 * time.Minute)
	points[recent] = 5
	if got := get("/api/market/listings/1", "interval=1h"); len(got) == 0 || !got[len(got)-1].Timestamp.Equal(recent.Truncate(time.Hour)) {
		t.Errorf("default range: %+v", got)
	}
}
