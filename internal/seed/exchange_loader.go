package seed

import (
	_ "embed" // for exchangesCSV
	"encoding/csv"
	"fmt"
	"strings"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"gorm.io/gorm"
)

type countryMeta struct {
	Name            string
	Currency        string
	TimeZone        string
	OpenTime        string
	CloseTime       string
	PreMarketOpen   string
	PostMarketClose string
}

var countryInfo = map[string]countryMeta{
	"US": {Name: "United States", Currency: "USD", TimeZone: "America/New_York", OpenTime: "09:30", CloseTime: "16:00", PreMarketOpen: "04:00", PostMarketClose: "20:00"},
	"GB": {Name: "United Kingdom", Currency: "GBP", TimeZone: "Europe/London", OpenTime: "08:00", CloseTime: "16:30"},
	"DE": {Name: "Germany", Currency: "EUR", TimeZone: "Europe/Berlin", OpenTime: "09:00", CloseTime: "17:30", PreMarketOpen: "08:00", PostMarketClose: "22:00"},
	"FR": {Name: "France", Currency: "EUR", TimeZone: "Europe/Paris", OpenTime: "09:00", CloseTime: "17:30"},
	"JP": {Name: "Japan", Currency: "JPY", TimeZone: "Asia/Tokyo", OpenTime: "09:00", CloseTime: "15:00"},
	"CN": {Name: "China", Currency: "CNY", TimeZone: "Asia/Shanghai", OpenTime: "09:30", CloseTime: "15:00"},
	"HK": {Name: "Hong Kong", Currency: "HKD", TimeZone: "Asia/Hong_Kong", OpenTime: "09:30", CloseTime: "16:00"},
	"SG": {Name: "Singapore", Currency: "SGD", TimeZone: "Asia/Singapore", OpenTime: "09:00", CloseTime: "17:00"},
	"AU": {Name: "Australia", Currency: "AUD", TimeZone: "Australia/Sydney", OpenTime: "10:00", CloseTime: "16:00", PreMarketOpen: "07:00", PostMarketClose: "18:00"},
	"CA": {Name: "Canada", Currency: "CAD", TimeZone: "America/Toronto", OpenTime: "09:30", CloseTime: "16:00"},
	"CH": {Name: "Switzerland", Currency: "CHF", TimeZone: "Europe/Zurich", OpenTime: "09:00", CloseTime: "17:30"},
	"BR": {Name: "Brazil", Currency: "BRL", TimeZone: "America/Sao_Paulo", OpenTime: "10:00", CloseTime: "17:00"},
	"IN": {Name: "India", Currency: "INR", TimeZone: "Asia/Kolkata", OpenTime: "09:15", CloseTime: "15:30"},
	"KR": {Name: "South Korea", Currency: "KRW", TimeZone: "Asia/Seoul", OpenTime: "09:00", CloseTime: "15:30"},
	"NL": {Name: "Netherlands", Currency: "EUR", TimeZone: "Europe/Amsterdam", OpenTime: "09:00", CloseTime: "17:30"},
	"ES": {Name: "Spain", Currency: "EUR", TimeZone: "Europe/Madrid", OpenTime: "09:00", CloseTime: "17:30"},
	"IT": {Name: "Italy", Currency: "EUR", TimeZone: "Europe/Rome", OpenTime: "09:00", CloseTime: "17:30"},
	"SE": {Name: "Sweden", Currency: "SEK", TimeZone: "Europe/Stockholm", OpenTime: "09:00", CloseTime: "17:30"},
	"RU": {Name: "Russia", Currency: "RUB", TimeZone: "Europe/Moscow", OpenTime: "10:00", CloseTime: "18:50"},
	"ZA": {Name: "South Africa", Currency: "ZAR", TimeZone: "Africa/Johannesburg", OpenTime: "09:00", CloseTime: "17:00"},
	"RS": {Name: "Serbia", Currency: "RSD", TimeZone: "Europe/Belgrade", OpenTime: "10:00", CloseTime: "14:00"},
	"NO": {Name: "Norway", Currency: "NOK", TimeZone: "Europe/Oslo", OpenTime: "09:00", CloseTime: "16:20"},
	"DK": {Name: "Denmark", Currency: "DKK", TimeZone: "Europe/Copenhagen", OpenTime: "09:00", CloseTime: "17:00"},
	"FI": {Name: "Finland", Currency: "EUR", TimeZone: "Europe/Helsinki", OpenTime: "10:00", CloseTime: "18:30"},
	"AT": {Name: "Austria", Currency: "EUR", TimeZone: "Europe/Vienna", OpenTime: "09:00", CloseTime: "17:30"},
	"BE": {Name: "Belgium", Currency: "EUR", TimeZone: "Europe/Brussels", OpenTime: "09:00", CloseTime: "17:30"},
	"PL": {Name: "Poland", Currency: "PLN", TimeZone: "Europe/Warsaw", OpenTime: "09:00", CloseTime: "17:00"},
	"IE": {Name: "Ireland", Currency: "EUR", TimeZone: "Europe/Dublin", OpenTime: "08:00", CloseTime: "16:30"},
	"MX": {Name: "Mexico", Currency: "MXN", TimeZone: "America/Mexico_City", OpenTime: "08:30", CloseTime: "15:00"},
	"TW": {Name: "Taiwan", Currency: "TWD", TimeZone: "Asia/Taipei", OpenTime: "09:00", CloseTime: "13:30"},
	"TH": {Name: "Thailand", Currency: "THB", TimeZone: "Asia/Bangkok", OpenTime: "10:00", CloseTime: "16:30"},
	"MY": {Name: "Malaysia", Currency: "MYR", TimeZone: "Asia/Kuala_Lumpur", OpenTime: "09:00", CloseTime: "17:00"},
	"ID": {Name: "Indonesia", Currency: "IDR", TimeZone: "Asia/Jakarta", OpenTime: "09:00", CloseTime: "16:00"},
	"PH": {Name: "Philippines", Currency: "PHP", TimeZone: "Asia/Manila", OpenTime: "09:30", CloseTime: "15:30"},
	"NZ": {Name: "New Zealand", Currency: "NZD", TimeZone: "Pacific/Auckland", OpenTime: "10:00", CloseTime: "16:45"},
	"IL": {Name: "Israel", Currency: "ILS", TimeZone: "Asia/Jerusalem", OpenTime: "09:59", CloseTime: "17:15"},
	"AE": {Name: "United Arab Emirates", Currency: "AED", TimeZone: "Asia/Dubai", OpenTime: "10:00", CloseTime: "14:00"},
	"SA": {Name: "Saudi Arabia", Currency: "SAR", TimeZone: "Asia/Riyadh", OpenTime: "10:00", CloseTime: "15:00"},
	"QA": {Name: "Qatar", Currency: "QAR", TimeZone: "Asia/Qatar", OpenTime: "09:30", CloseTime: "13:00"},
	"CL": {Name: "Chile", Currency: "CLP", TimeZone: "America/Santiago", OpenTime: "09:30", CloseTime: "16:00"},
	"CO": {Name: "Colombia", Currency: "COP", TimeZone: "America/Bogota", OpenTime: "09:30", CloseTime: "16:00"},
	"PE": {Name: "Peru", Currency: "PEN", TimeZone: "America/Lima", OpenTime: "09:00", CloseTime: "15:00"},
	"TR": {Name: "Turkey", Currency: "TRY", TimeZone: "Europe/Istanbul", OpenTime: "10:00", CloseTime: "18:00"},
	"CZ": {Name: "Czech Republic", Currency: "CZK", TimeZone: "Europe/Prague", OpenTime: "09:00", CloseTime: "17:00"},
	"HU": {Name: "Hungary", Currency: "HUF", TimeZone: "Europe/Budapest", OpenTime: "09:00", CloseTime: "17:00"},
	"PK": {Name: "Pakistan", Currency: "PKR", TimeZone: "Asia/Karachi", OpenTime: "09:30", CloseTime: "15:30"},
	"VN": {Name: "Vietnam", Currency: "VND", TimeZone: "Asia/Ho_Chi_Minh", OpenTime: "09:00", CloseTime: "15:00"},
	"EG": {Name: "Egypt", Currency: "EGP", TimeZone: "Africa/Cairo", OpenTime: "10:00", CloseTime: "14:30"},
	"NG": {Name: "Nigeria", Currency: "NGN", TimeZone: "Africa/Lagos", OpenTime: "09:30", CloseTime: "14:30"},
	"KE": {Name: "Kenya", Currency: "KES", TimeZone: "Africa/Nairobi", OpenTime: "09:00", CloseTime: "15:00"},
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// exchangesCSV lists 101 operating exchanges with their codes from the public
// ISO 10383 register, and whether stocks or only derivatives are traded there.
//
//go:embed exchanges.csv
var exchangesCSV string

func exchangeRows() ([][]string, error) {
	rows, err := csv.NewReader(strings.NewReader(exchangesCSV)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read the list of exchanges: %w", err)
	}
	return rows[1:], nil // the first row names the columns
}

// stockExchangeMICs returns the codes of the exchanges on which stocks trade.
func stockExchangeMICs() (map[string]bool, error) {
	rows, err := exchangeRows()
	codes := make(map[string]bool, len(rows))
	for _, row := range rows {
		codes[row[0]] = row[4] == "stocks"
	}
	return codes, err
}

// SeedExchanges stores the exchanges and returns how many there are. Opening
// hours and currency are those of the country.
func SeedExchanges(db *gorm.DB) (int, error) {
	rows, err := exchangeRows()
	if err != nil {
		return 0, err
	}
	repo := repository.NewExchangeRepository(db)
	count := 0
	for _, row := range rows {
		mic, acronym, name, country := row[0], row[1], row[2], row[3]
		meta, ok := countryInfo[country]
		if !ok {
			return count, fmt.Errorf("exchange %s: unknown country %s", mic, country)
		}
		if err := repo.Upsert(&model.StockExchange{
			Name:            name,
			Acronym:         acronym,
			MICCode:         mic,
			Polity:          meta.Name,
			Currency:        meta.Currency,
			TimeZone:        meta.TimeZone,
			OpenTime:        meta.OpenTime,
			CloseTime:       meta.CloseTime,
			PreMarketOpen:   optStr(meta.PreMarketOpen),
			PostMarketClose: optStr(meta.PostMarketClose),
		}); err != nil {
			return count, fmt.Errorf("store %s: %w", mic, err)
		}
		count++
	}
	return count, nil
}
