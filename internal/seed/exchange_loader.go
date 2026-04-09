package seed

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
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

var allowedCountries = map[string]bool{
	"US": true, "GB": true, "DE": true, "FR": true, "JP": true, "CN": true,
	"HK": true, "SG": true, "AU": true, "CA": true, "CH": true, "BR": true,
	"IN": true, "KR": true, "NL": true, "ES": true, "IT": true, "SE": true,
	"RU": true, "ZA": true, "RS": true, "NO": true, "DK": true, "FI": true,
	"AT": true, "BE": true, "PL": true, "IE": true, "MX": true, "TW": true,
	"TH": true, "MY": true, "ID": true, "PH": true, "NZ": true, "IL": true,
	"AE": true, "SA": true, "QA": true, "CL": true, "CO": true, "PE": true,
	"TR": true, "CZ": true, "HU": true, "PK": true, "VN": true, "EG": true,
	"NG": true, "KE": true,
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// LoadExchangesFromCSV parses the ISO10383 CSV file and upserts exchanges into the DB.
// Returns the count of exchanges seeded and any error.
// Falls back to a hardcoded list if the CSV file cannot be read or parsed.
func LoadExchangesFromCSV(db *gorm.DB, csvPath string) (int, error) {
	repo := repository.NewExchangeRepository(db)
	// seenAcronyms tracks acronyms used in this seeding run to avoid duplicate key violations.
	seenAcronyms := make(map[string]bool)

	f, err := os.Open(csvPath)
	if err != nil {
		return seedFallback(repo)
	}
	defer f.Close()

	reader := csv.NewReader(f)
	reader.Comma = ';'
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	// Read header row and build column index map
	header, err := reader.Read()
	if err != nil {
		return seedFallback(repo)
	}

	colIdx := make(map[string]int)
	for i, h := range header {
		colIdx[strings.TrimSpace(h)] = i
	}

	getCol := func(row []string, name string) string {
		idx, ok := colIdx[name]
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	// Find country code column (header name varies)
	countryColName := "ISO COUNTRY CODE (ISO 3166)"
	if _, ok := colIdx[countryColName]; !ok {
		for k := range colIdx {
			if strings.Contains(strings.ToUpper(k), "ISO COUNTRY CODE") || strings.Contains(strings.ToUpper(k), "COUNTRY") {
				countryColName = k
				break
			}
		}
	}

	count := 0
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Skip malformed rows
			continue
		}

		status := getCol(row, "STATUS")
		categoryCode := getCol(row, "MARKET CATEGORY CODE")
		countryCode := getCol(row, countryColName)
		mic := getCol(row, "MIC")
		name := getCol(row, "MARKET NAME-INSTITUTION DESCRIPTION")
		acronym := getCol(row, "ACRONYM")

		if strings.ToUpper(status) != "ACTIVE" {
			continue
		}
		if strings.ToUpper(categoryCode) != "OPRT" {
			continue
		}
		if !allowedCountries[strings.ToUpper(countryCode)] {
			continue
		}
		if mic == "" || name == "" {
			continue
		}

		// Use MIC as acronym if empty
		if acronym == "" {
			acronym = mic
		}
		// Deduplicate acronyms: if already seen in this run, append the MIC code.
		if seenAcronyms[acronym] {
			acronym = acronym + "_" + mic
		}
		seenAcronyms[acronym] = true

		meta, ok := countryInfo[strings.ToUpper(countryCode)]
		if !ok {
			continue
		}

		exchange := &model.StockExchange{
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
		}

		if err := repo.Upsert(exchange); err != nil {
			return count, fmt.Errorf("upsert %s: %w", mic, err)
		}
		count++
	}

	if count == 0 {
		return seedFallback(repo)
	}

	return count, nil
}

type fallbackExchange struct {
	Name            string
	Acronym         string
	MICCode         string
	CountryCode     string
}

var fallbackExchanges = []fallbackExchange{
	{Name: "New York Stock Exchange", Acronym: "NYSE", MICCode: "XNYS", CountryCode: "US"},
	{Name: "NASDAQ", Acronym: "NASDAQ", MICCode: "XNAS", CountryCode: "US"},
	{Name: "London Stock Exchange", Acronym: "LSE", MICCode: "XLON", CountryCode: "GB"},
	{Name: "Tokyo Stock Exchange", Acronym: "TSE", MICCode: "XJPX", CountryCode: "JP"},
	{Name: "Shanghai Stock Exchange", Acronym: "SSE", MICCode: "XSHG", CountryCode: "CN"},
	{Name: "Hong Kong Stock Exchange", Acronym: "HKEX", MICCode: "XHKG", CountryCode: "HK"},
	{Name: "Euronext Paris", Acronym: "ENX", MICCode: "XPAR", CountryCode: "FR"},
	{Name: "Deutsche Boerse", Acronym: "FRA", MICCode: "XFRA", CountryCode: "DE"},
	{Name: "Australian Securities Exchange", Acronym: "ASX", MICCode: "XASX", CountryCode: "AU"},
	{Name: "Toronto Stock Exchange", Acronym: "TSX", MICCode: "XTSE", CountryCode: "CA"},
	{Name: "SIX Swiss Exchange", Acronym: "SIX", MICCode: "XSWX", CountryCode: "CH"},
	{Name: "Bombay Stock Exchange", Acronym: "BSE", MICCode: "XBOM", CountryCode: "IN"},
	{Name: "Korea Exchange", Acronym: "KRX", MICCode: "XKRX", CountryCode: "KR"},
	{Name: "Singapore Exchange", Acronym: "SGX", MICCode: "XSES", CountryCode: "SG"},
	{Name: "B3 - Brasil Bolsa Balcao", Acronym: "BOVESPA", MICCode: "BVMF", CountryCode: "BR"},
	{Name: "Johannesburg Stock Exchange", Acronym: "JSE", MICCode: "XJSE", CountryCode: "ZA"},
	{Name: "Belgrade Stock Exchange", Acronym: "BELEX", MICCode: "XBEL", CountryCode: "RS"},
	{Name: "Bolsa Mexicana de Valores", Acronym: "BMV", MICCode: "XMEX", CountryCode: "MX"},
	{Name: "Taiwan Stock Exchange", Acronym: "TWSE", MICCode: "XTAI", CountryCode: "TW"},
	{Name: "Stock Exchange of Thailand", Acronym: "SET", MICCode: "XBKK", CountryCode: "TH"},
	{Name: "Bursa Malaysia", Acronym: "KLSE", MICCode: "XKLS", CountryCode: "MY"},
	{Name: "Indonesia Stock Exchange", Acronym: "IDX", MICCode: "XIDX", CountryCode: "ID"},
	{Name: "Philippine Stock Exchange", Acronym: "PSE", MICCode: "XPHS", CountryCode: "PH"},
	{Name: "New Zealand Exchange", Acronym: "NZX", MICCode: "XNZE", CountryCode: "NZ"},
	{Name: "Tel Aviv Stock Exchange", Acronym: "TASE", MICCode: "XTAE", CountryCode: "IL"},
}

func seedFallback(repo *repository.ExchangeRepository) (int, error) {
	count := 0
	for _, fb := range fallbackExchanges {
		meta, ok := countryInfo[fb.CountryCode]
		if !ok {
			continue
		}

		exchange := &model.StockExchange{
			Name:            fb.Name,
			Acronym:         fb.Acronym,
			MICCode:         fb.MICCode,
			Polity:          meta.Name,
			Currency:        meta.Currency,
			TimeZone:        meta.TimeZone,
			OpenTime:        meta.OpenTime,
			CloseTime:       meta.CloseTime,
			PreMarketOpen:   optStr(meta.PreMarketOpen),
			PostMarketClose: optStr(meta.PostMarketClose),
		}

		if err := repo.Upsert(exchange); err != nil {
			return count, fmt.Errorf("fallback upsert %s: %w", fb.MICCode, err)
		}
		count++
	}
	return count, nil
}
