package model

import "time"

type Bank struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	Name      string    `gorm:"not null" json:"name"`
	APIKey    string    `gorm:"uniqueIndex;type:varchar(130);not null" json:"api_key"`
	CreatedAt time.Time `json:"created_at"`
}
