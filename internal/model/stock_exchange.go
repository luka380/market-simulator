package model

import "time"

type StockExchange struct {
	ID              uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	Name            string    `gorm:"not null" json:"name"`
	Acronym         string    `gorm:"uniqueIndex;not null" json:"acronym"`
	MICCode         string    `gorm:"uniqueIndex;not null;column:mic_code" json:"mic_code"`
	Polity          string    `gorm:"not null" json:"polity"`
	Currency        string    `gorm:"type:varchar(3);not null" json:"currency"`
	TimeZone        string    `gorm:"not null" json:"time_zone"`
	OpenTime        string    `gorm:"type:varchar(5);not null" json:"open_time"`
	CloseTime       string    `gorm:"type:varchar(5);not null" json:"close_time"`
	PreMarketOpen   *string   `gorm:"type:varchar(5)" json:"pre_market_open"`
	PostMarketClose *string   `gorm:"type:varchar(5)" json:"post_market_close"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}
