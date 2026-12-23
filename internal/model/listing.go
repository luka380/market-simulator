package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type Listing struct {
	ID           uint64        `gorm:"primaryKey;autoIncrement" json:"id"`
	SecurityID   uint64        `gorm:"not null;uniqueIndex:idx_listings_security_unique" json:"security_id"`
	SecurityType string        `gorm:"type:varchar(10);not null;uniqueIndex:idx_listings_security_unique" json:"security_type"`
	ExchangeID   uint64        `gorm:"not null;uniqueIndex:idx_listings_security_unique;index" json:"exchange_id"`
	Exchange     StockExchange `gorm:"foreignKey:ExchangeID" json:"-"`
	// Price is the middle between the best bid and the best ask, or the price of
	// the last trade while one side of the book is empty.
	Price          decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"price"`
	LastTradePrice decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"last_trade_price"` // zero before the first trade
	// Open, High, Low and Volume cover the current trading day. Change is the
	// difference to PreviousClose, the last price of the day before.
	Open          decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"open"`
	High          decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"high"`
	Low           decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"low"`
	PreviousClose decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"previous_close"`
	Change        decimal.Decimal `gorm:"type:numeric(18,8);not null;default:0" json:"change"`
	Volume        int64           `gorm:"not null;default:0" json:"volume"`
	LastRefresh   time.Time       `json:"last_refresh"`
	// ExpiredAt is the market time at which a contract expired. Expired listings
	// are no longer traded and appear in no list.
	ExpiredAt *time.Time `gorm:"index" json:"expired_at,omitempty"`
	Version   int64      `gorm:"not null;default:1" json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func (l *Listing) BeforeUpdate(tx *gorm.DB) error {
	tx.Statement.Where("version = ?", l.Version)
	l.Version++
	return nil
}
