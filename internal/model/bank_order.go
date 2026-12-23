package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type BankOrder struct {
	ID             uint64           `gorm:"primaryKey;autoIncrement" json:"id"`
	BankID         uint64           `gorm:"not null;index;uniqueIndex:idx_bank_orders_reference" json:"bank_id"`
	Bank           Bank             `gorm:"foreignKey:BankID" json:"-"`
	ListingID      uint64           `gorm:"not null;index" json:"listing_id"`
	Listing        Listing          `gorm:"foreignKey:ListingID" json:"-"`
	Direction      string           `gorm:"type:varchar(4);not null" json:"direction"`
	OrderType      string           `gorm:"type:varchar(10);not null" json:"order_type"`
	Quantity       int64            `gorm:"not null" json:"quantity"`
	FilledQuantity int64            `gorm:"not null;default:0" json:"filled_quantity"`
	LimitValue     *decimal.Decimal `gorm:"type:numeric(18,8)" json:"limit_value"`
	StopValue      *decimal.Decimal `gorm:"type:numeric(18,8)" json:"stop_value"`
	AllOrNone      bool             `gorm:"not null;default:false" json:"all_or_none"`
	CallbackURL    string           `gorm:"not null;default:''" json:"-"` // called for every fill, if set
	Status         string           `gorm:"type:varchar(10);not null;default:'active'" json:"status"`
	// ClientReference is chosen by the bank, which can send the order again with it.
	ClientReference *string   `gorm:"type:varchar(64);uniqueIndex:idx_bank_orders_reference" json:"client_reference"`
	Version         int64     `gorm:"not null;default:1" json:"version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (bo *BankOrder) BeforeUpdate(tx *gorm.DB) error {
	tx.Statement.Where("version = ?", bo.Version)
	bo.Version++
	return nil
}
