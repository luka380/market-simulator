// Package contracts creates options and futures and replaces them when they
// expire.
package contracts

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/pricing"
)

const day = 24 * time.Hour

// strikesPerSide is how many strike prices lie above and below the stock price.
const strikesPerSide = 5

// SettlementDates returns the dates on which the options listed on a day
// expire: five in steps of 6 days and six in steps of 30 days.
func SettlementDates(today time.Time) []time.Time {
	today = today.UTC().Truncate(day)
	var dates []time.Time
	for i := 1; i <= 5; i++ {
		dates = append(dates, today.AddDate(0, 0, i*6))
	}
	for i := 1; i <= 6; i++ {
		dates = append(dates, today.AddDate(0, 0, i*30+30))
	}
	return dates
}

// NewSeries returns the options on one stock that expire together: a call and a
// put for each of 11 strike prices around the stock price, lowest first.
func NewSeries(stock *model.Stock, stockPrice float64, settlement, today time.Time) []model.Option {
	middle := max(int(stockPrice+0.5), strikesPerSide+1) // no strike below 1

	var series []model.Option
	for strike := middle - strikesPerSide; strike <= middle+strikesPerSide; strike++ {
		series = append(series, newOptions(stock, stockPrice, strike, settlement, today)...)
	}
	return series
}

// newOptions returns the call and the put with one strike price.
func newOptions(stock *model.Stock, stockPrice float64, strike int, settlement, today time.Time) []model.Option {
	var options []model.Option
	for _, kind := range []string{"CALL", "PUT"} {
		option := model.Option{
			// {stock}{YYMMDD}{C|P}{strike in cents, 8 digits}
			Ticker:         fmt.Sprintf("%s%s%s%08d", stock.Ticker, settlement.Format("060102"), kind[:1], strike*100),
			Name:           fmt.Sprintf("%s %s $%d %s", stock.Name, settlement.Format("Jan 2006"), strike, kind),
			StockID:        stock.ID,
			OptionType:     kind,
			StrikePrice:    decimal.NewFromInt(int64(strike)),
			SettlementDate: settlement,
		}
		value(&option, stockPrice, pricing.Volatility(stockPrice), today)
		options = append(options, option)
	}
	return options
}

// lowestPremium keeps an option that is almost certainly worthless tradable.
const lowestPremium = 0.01

// value sets the premium that follows from the stock price and the volatility.
func value(o *model.Option, stockPrice, volatility float64, now time.Time) {
	premium := pricing.OptionPremium(o.OptionType, stockPrice, o.StrikePrice.InexactFloat64(), volatility, pricing.Years(now, o.SettlementDate))
	o.ImpliedVolatility = decimal.NewFromFloat(volatility).Round(6)
	o.Premium = decimal.NewFromFloat(max(premium, lowestPremium)).Round(4)
}

// nextSettlement returns the first of the usual dates that no series in use
// covers. With all but one of them in use there is always one.
func nextSettlement(today time.Time, inUse []time.Time) time.Time {
	dates := SettlementDates(today)
	for _, date := range dates {
		covered := false
		for _, used := range inUse {
			// Half a step: one series cannot cover two dates.
			covered = covered || used.Sub(date).Abs() < 3*day
		}
		if !covered {
			return date
		}
	}
	return dates[len(dates)-1].AddDate(0, 0, 30)
}

// nextFuture returns the same contract for the same month of the next year that
// is still to come.
func nextFuture(old *model.FuturesContract, today time.Time) model.FuturesContract {
	next := model.FuturesContract{
		ContractSize: old.ContractSize, ContractUnit: old.ContractUnit, ExchangeID: old.ExchangeID,
		SettlementDate: old.SettlementDate.UTC(),
	}
	for !next.SettlementDate.After(today) {
		next.SettlementDate = next.SettlementDate.AddDate(1, 0, 0)
	}
	// Ticker "CLN26" ends with the year, name "Crude Oil Futures (Jul 2026)" with
	// the year and a bracket.
	year := next.SettlementDate.Year()
	next.Ticker = fmt.Sprintf("%s%02d", old.Ticker[:len(old.Ticker)-2], year%100)
	next.Name = fmt.Sprintf("%s%d)", old.Name[:len(old.Name)-5], year)
	return next
}
