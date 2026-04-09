package model

import (
	"time"

	"github.com/shopspring/decimal"
)

type Trade struct {
	ID          uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	ListingID   uint64          `gorm:"not null;index" json:"listing_id"`
	Listing     Listing         `gorm:"foreignKey:ListingID" json:"-"`
	BuyEntryID  uint64          `gorm:"not null;index" json:"buy_entry_id"`
	BuyEntry    OrderBookEntry  `gorm:"foreignKey:BuyEntryID" json:"-"`
	SellEntryID uint64          `gorm:"not null;index" json:"sell_entry_id"`
	SellEntry   OrderBookEntry  `gorm:"foreignKey:SellEntryID" json:"-"`
	Price       decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"price"`
	Quantity    int64           `gorm:"not null" json:"quantity"`
	ExecutedAt  time.Time       `gorm:"not null" json:"executed_at"`
}
