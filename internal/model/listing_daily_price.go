package model

import (
	"time"

	"github.com/shopspring/decimal"
)

type ListingDailyPrice struct {
	ID        uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	ListingID uint64          `gorm:"not null;uniqueIndex:idx_daily_price_listing_date" json:"listing_id"`
	Listing   Listing         `gorm:"foreignKey:ListingID" json:"-"`
	Date      time.Time       `gorm:"type:date;not null;uniqueIndex:idx_daily_price_listing_date" json:"date"`
	Open      decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"open"`
	High      decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"high"`
	Low       decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"low"`
	Close     decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"close"`
	Volume    int64           `gorm:"not null" json:"volume"`
}
