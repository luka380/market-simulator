package model

import (
	"time"

	"github.com/shopspring/decimal"
)

type ProtocolSettlement struct {
	ID              uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	ReservationID   *uint64         `gorm:"index" json:"reservation_id,omitempty"`
	OrderID         *uint64         `gorm:"index" json:"order_id,omitempty"`
	Direction       string          `gorm:"type:varchar(4);not null" json:"direction"`
	Ticker          string          `gorm:"not null" json:"ticker"`
	Quantity        int64           `gorm:"not null" json:"quantity"`
	Price           decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"price"`
	TotalCost       decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"total_cost"`
	CounterpartyURL string          `gorm:"not null" json:"counterparty_url"`
	Status          string          `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}
