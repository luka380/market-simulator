package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type Option struct {
	ID                uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	Ticker            string          `gorm:"uniqueIndex;type:varchar(30);not null" json:"ticker"`
	Name              string          `gorm:"not null" json:"name"`
	StockID           uint64          `gorm:"not null;index" json:"stock_id"`
	Stock             Stock           `gorm:"foreignKey:StockID" json:"-"`
	OptionType        string          `gorm:"type:varchar(4);not null" json:"option_type"`
	StrikePrice       decimal.Decimal `gorm:"type:numeric(18,4);not null" json:"strike_price"`
	ImpliedVolatility decimal.Decimal `gorm:"type:numeric(10,6);not null;default:1.0" json:"implied_volatility"`
	Premium           decimal.Decimal `gorm:"type:numeric(18,4);not null" json:"premium"`
	OpenInterest      int64           `gorm:"not null;default:0" json:"open_interest"`
	SettlementDate    time.Time       `gorm:"not null" json:"settlement_date"`
	Version           int64           `gorm:"not null;default:1" json:"version"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

func (o *Option) BeforeUpdate(tx *gorm.DB) error {
	tx.Statement.Where("version = ?", o.Version)
	o.Version++
	return nil
}
