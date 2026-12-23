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
	// A failed settlement has to be undone by the client. The message is repeated
	// at NextReversalAt until the client has accepted it.
	ReversalStatus   string     `gorm:"type:varchar(10);not null;default:'';index" json:"reversal_status,omitempty"` // pending, accepted or abandoned
	ReversalAttempts int        `gorm:"not null;default:0" json:"reversal_attempts,omitempty"`
	NextReversalAt   *time.Time `json:"next_reversal_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
