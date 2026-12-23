package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"gorm.io/gorm"
)

type Bank struct {
	ID   uint64 `gorm:"primaryKey;autoIncrement" json:"id"`
	Name string `gorm:"not null" json:"name"`
	// APIKey is set only on a bank that was just created and is never stored.
	APIKey     string    `gorm:"-" json:"api_key,omitempty"`
	APIKeyHash string    `gorm:"uniqueIndex;type:varchar(64);not null" json:"-"`
	CreatedAt  time.Time `json:"created_at"`
}

// HashAPIKey returns the form in which a key is stored. The keys are 32 random
// bytes, so they cannot be guessed and need no salt or slow password hash.
func HashAPIKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (b *Bank) BeforeCreate(*gorm.DB) error {
	if b.APIKey == "" {
		return errors.New("a bank needs an API key")
	}
	b.APIKeyHash = HashAPIKey(b.APIKey)
	return nil
}
