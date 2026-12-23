package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type OrderBookEntry struct {
	ID                uint64           `gorm:"primaryKey;autoIncrement" json:"id"`
	ListingID         uint64           `gorm:"not null;index:idx_orderbook_matching;index:idx_orderbook_active,where:status = 'active'" json:"listing_id"`
	Listing           Listing          `gorm:"foreignKey:ListingID" json:"-"`
	Direction         string           `gorm:"type:varchar(4);not null;index:idx_orderbook_matching" json:"direction"`
	OrderType         string           `gorm:"type:varchar(10);not null" json:"order_type"`
	Price             *decimal.Decimal `gorm:"type:numeric(18,8)" json:"price"`
	StopPrice         *decimal.Decimal `gorm:"type:numeric(18,8)" json:"stop_price"`
	Quantity          int64            `gorm:"not null" json:"quantity"`
	RemainingQuantity int64            `gorm:"not null" json:"remaining_quantity"`
	AllOrNone         bool             `gorm:"not null;default:false" json:"all_or_none"`
	AgentID           *uint64          `gorm:"index;index:idx_orderbook_agent_active,where:status = 'active'" json:"agent_id"`
	Agent             *SimAgent        `gorm:"foreignKey:AgentID" json:"-"`
	BankOrderID       *uint64          `gorm:"index" json:"bank_order_id"`
	Settles           bool             `gorm:"not null;default:false" json:"-"` // fills are settled with the bank, see ProtocolSettlement
	Status            string           `gorm:"type:varchar(10);not null;default:'active';index:idx_orderbook_matching" json:"status"`
	ReservedUntil     *time.Time       `json:"reserved_until"`
	Version           int64            `gorm:"not null;default:1" json:"version"`
	CreatedAt         time.Time        `gorm:"index:idx_orderbook_matching" json:"created_at"`
}

func (o *OrderBookEntry) BeforeUpdate(tx *gorm.DB) error {
	tx.Statement.Where("version = ?", o.Version)
	o.Version++
	return nil
}
