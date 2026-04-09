package model

import "time"

type ForexPair struct {
	ID            uint64        `gorm:"primaryKey;autoIncrement" json:"id"`
	Ticker        string        `gorm:"uniqueIndex;type:varchar(7);not null" json:"ticker"`
	Name          string        `gorm:"not null" json:"name"`
	BaseCurrency  string        `gorm:"type:varchar(3);not null" json:"base_currency"`
	QuoteCurrency string        `gorm:"type:varchar(3);not null" json:"quote_currency"`
	Liquidity     string        `gorm:"type:varchar(10);not null" json:"liquidity"`
	ExchangeID    uint64        `gorm:"not null;index" json:"exchange_id"`
	Exchange      StockExchange `gorm:"foreignKey:ExchangeID" json:"-"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}
