package model

import (
	"time"

	"github.com/shopspring/decimal"
)

type BankOrderFill struct {
	ID          uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	BankOrderID uint64          `gorm:"not null;index" json:"bank_order_id"`
	BankOrder   BankOrder       `gorm:"foreignKey:BankOrderID" json:"-"`
	TradeID     uint64          `gorm:"not null;index" json:"trade_id"`
	Trade       Trade           `gorm:"foreignKey:TradeID" json:"-"`
	Price       decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"price"`
	Quantity    int64           `gorm:"not null" json:"quantity"`
	TotalCost   decimal.Decimal `gorm:"type:numeric(24,8);not null" json:"total_cost"`
	FilledAt    time.Time       `gorm:"not null" json:"filled_at"`
}
