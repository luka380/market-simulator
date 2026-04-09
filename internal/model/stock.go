package model

import (
	"time"

	"github.com/shopspring/decimal"
)

type Stock struct {
	ID                uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	Ticker            string          `gorm:"uniqueIndex;type:varchar(10);not null" json:"ticker"`
	Name              string          `gorm:"not null" json:"name"`
	OutstandingShares int64           `gorm:"not null" json:"outstanding_shares"`
	DividendYield     decimal.Decimal `gorm:"type:numeric(10,6);not null;default:0" json:"dividend_yield"`
	ExchangeID        uint64          `gorm:"not null;index" json:"exchange_id"`
	Exchange          StockExchange   `gorm:"foreignKey:ExchangeID" json:"-"`
	Sector            string          `gorm:"not null" json:"sector"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}
