// Package pricing calculates what securities are worth in theory: options from
// the price of their stock, futures from the price of their commodity, and a
// slowly moving fair value for everything the agents trade.
package pricing

import (
	"math"
	"time"
)

const year = 365 * 24 * time.Hour

// Years returns the time between two moments in years, never less than zero.
func Years(from, to time.Time) float64 {
	return max(to.Sub(from).Hours()/year.Hours(), 0)
}

// OptionPremium returns the value of a European option by the formula of Black
// and Scholes. Interest and dividends are left out: agents earn neither.
func OptionPremium(kind string, stockPrice, strike, volatility, years float64) float64 {
	if stockPrice <= 0 || strike <= 0 {
		return 0
	}
	call := max(stockPrice-strike, 0) // what it is worth at the last moment
	if deviation := volatility * math.Sqrt(years); deviation > 0 {
		d1 := math.Log(stockPrice/strike)/deviation + deviation/2
		call = stockPrice*normal(d1) - strike*normal(d1-deviation)
	}
	if kind == "PUT" {
		return max(call-stockPrice+strike, 0) // put-call parity
	}
	return max(call, 0)
}

// normal is the cumulative distribution function of the normal distribution.
func normal(x float64) float64 { return math.Erfc(-x/math.Sqrt2) / 2 }

// Volatility estimates how much a stock moves in a year from its price: cheaper
// stocks move more.
func Volatility(stockPrice float64) float64 {
	return min(max(0.2+(1.0-stockPrice/500.0)*0.3, 0.15), 0.60)
}

// VolatilityAfter is Volatility right after the stock moved by a fraction of its
// price. Options become dearer when a stock falls and cheaper when it rises.
func VolatilityAfter(stockPrice, moved float64) float64 {
	return Volatility(stockPrice) * (1 + min(max(-2*moved, -0.2), 0.5))
}

// carry is how much more a contract on a commodity costs for each year until it
// settles. Storing gold costs money, so later contracts cost more (contango).
// Those who need oil pay more to have it now, so later contracts cost less
// (backwardation).
var carry = map[string]float64{
	"CL": -0.06, "NG": 0.08,
	"GC": 0.04, "SI": 0.04, "HG": 0.02, "PL": 0.03, "PA": -0.02,
	"ZW": 0.05, "ZC": 0.05, "ZS": 0.03, "KC": 0.04, "SB": -0.03, "CT": 0.03, "CC": -0.05,
	"LE": -0.02, "HE": 0.03, "LB": 0.02,
}

// FuturePrice returns what a contract is worth when the commodity costs spot
// today. The difference shrinks to nothing on the settlement date.
func FuturePrice(ticker string, spot, years float64) float64 {
	return spot * (1 + carry[CommodityCode(ticker)]*years)
}

// SpotPrice is the inverse of FuturePrice.
func SpotPrice(ticker string, future, years float64) float64 {
	return future / (1 + carry[CommodityCode(ticker)]*years)
}

// CommodityCode returns the first part of a future's ticker: "CL" for "CLN26".
func CommodityCode(ticker string) string {
	return ticker[:max(len(ticker)-3, 0)]
}
