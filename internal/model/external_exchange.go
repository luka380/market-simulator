package model

import "time"

type ExternalExchange struct {
	ID           uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	Name         string    `gorm:"not null" json:"name"`
	BaseURL      string    `gorm:"uniqueIndex;not null" json:"base_url"`
	Source       string    `gorm:"type:varchar(10);not null" json:"source"`
	BankID       *uint64   `gorm:"index" json:"bank_id,omitempty"`
	Bank         *Bank     `gorm:"foreignKey:BankID" json:"-"`
	ProtocolKey  string    `gorm:"not null" json:"protocol_key,omitempty"`
	Active       bool      `gorm:"not null;default:true" json:"active"`
	WebSocketURL *string   `gorm:"" json:"websocket_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
