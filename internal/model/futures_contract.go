package model

import "time"

type FuturesContract struct {
	ID             uint64        `gorm:"primaryKey;autoIncrement" json:"id"`
	Ticker         string        `gorm:"uniqueIndex;type:varchar(10);not null" json:"ticker"`
	Name           string        `gorm:"not null" json:"name"`
	ContractSize   int64         `gorm:"not null" json:"contract_size"`
	ContractUnit   string        `gorm:"type:varchar(20);not null" json:"contract_unit"`
	SettlementDate time.Time     `gorm:"not null" json:"settlement_date"`
	ExchangeID     uint64        `gorm:"not null;index" json:"exchange_id"`
	Exchange       StockExchange `gorm:"foreignKey:ExchangeID" json:"-"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}
