package model

import "github.com/shopspring/decimal"

type SimAgentHolding struct {
	ID             uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	AgentID        uint64          `gorm:"not null;uniqueIndex:idx_agent_listing" json:"agent_id"`
	Agent          SimAgent        `gorm:"foreignKey:AgentID" json:"-"`
	ListingID      uint64          `gorm:"not null;uniqueIndex:idx_agent_listing" json:"listing_id"`
	Listing        Listing         `gorm:"foreignKey:ListingID" json:"-"`
	Quantity       int64           `gorm:"not null" json:"quantity"`
	LockedQuantity int64           `gorm:"not null;default:0" json:"locked_quantity"`
	AvgBuyPrice    decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"avg_buy_price"`
}

func (h *SimAgentHolding) AvailableQuantity() int64 {
	return h.Quantity - h.LockedQuantity
}
