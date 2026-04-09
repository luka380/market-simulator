package model

import "github.com/shopspring/decimal"

type ReservationMatch struct {
	ID               uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	ReservationID    uint64          `gorm:"not null;index" json:"reservation_id"`
	Reservation      Reservation     `gorm:"foreignKey:ReservationID" json:"-"`
	OrderBookEntryID uint64          `gorm:"not null;index" json:"order_book_entry_id"`
	OrderBookEntry   OrderBookEntry  `gorm:"foreignKey:OrderBookEntryID" json:"-"`
	Price            decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"price"`
	Quantity         int64           `gorm:"not null" json:"quantity"`
}
