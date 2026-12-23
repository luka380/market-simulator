package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type Reservation struct {
	ID            uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	BankID        uint64          `gorm:"not null;index" json:"bank_id"`
	Bank          Bank            `gorm:"foreignKey:BankID" json:"-"`
	ListingID     uint64          `gorm:"not null;index" json:"listing_id"`
	Listing       Listing         `gorm:"foreignKey:ListingID" json:"-"`
	Direction     string          `gorm:"type:varchar(4);not null" json:"direction"`
	TotalQuantity int64           `gorm:"not null" json:"total_quantity"`
	TotalPrice    decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"total_price"`
	Status        string          `gorm:"type:varchar(10);not null;default:'pending'" json:"status"`
	ExpiresAt     time.Time       `gorm:"not null" json:"expires_at"`
	Version       int64           `gorm:"not null;default:1" json:"version"`
	CreatedAt     time.Time       `json:"created_at"`
}

func (r *Reservation) BeforeUpdate(tx *gorm.DB) error {
	tx.Statement.Where("version = ?", r.Version)
	r.Version++
	return nil
}
