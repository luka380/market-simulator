package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// The states of a settlement. When the client buys, it gets the stock first and
// then pays. When it sells through a reservation, it delivers the stock first and
// then gets its money; when a waiting order of it sells, the money comes first.
const (
	SettlementConfirming      = "confirming"       // begun, nothing has changed hands
	SettlementStockDelivered  = "stock_delivered"  // the client has the stock and has to pay
	SettlementPaymentSent     = "payment_sent"     // the client has the money and has to deliver
	SettlementPaymentReceived = "payment_received" // the client has paid
	SettlementStockReceived   = "stock_received"   // the client has delivered
	SettlementSettled         = "settled"
	SettlementFailed          = "settlement_failed"
)

// ProtocolSettlement is the exchange of stock and money with one client, for a
// reservation that it confirmed or for one fill of its order.
type ProtocolSettlement struct {
	ID            uint64  `gorm:"primaryKey;autoIncrement" json:"id"`
	BankID        uint64  `gorm:"not null;default:0;index" json:"bank_id"`
	ListingID     uint64  `gorm:"not null;default:0;index" json:"listing_id"`
	ReservationID *uint64 `gorm:"index" json:"reservation_id,omitempty"`
	OrderID       *uint64 `gorm:"index" json:"order_id,omitempty"`
	// GroupID joins the settlements that succeed or fail together, because they
	// belong to the two sides of a trade. It is the ID of the first of them.
	GroupID uint64 `gorm:"not null;default:0;index" json:"group_id"`
	// Done means that the client has done its part. The settlement ends when that
	// is true for its whole group.
	Done            bool            `gorm:"not null;default:false" json:"done"`
	Deadline        *time.Time      `gorm:"index" json:"deadline,omitempty"`
	Direction       string          `gorm:"type:varchar(4);not null" json:"direction"`
	Ticker          string          `gorm:"not null" json:"ticker"`
	Quantity        int64           `gorm:"not null" json:"quantity"`
	Price           decimal.Decimal `gorm:"type:numeric(18,8);not null" json:"price"`
	TotalCost       decimal.Decimal `gorm:"type:numeric(24,8);not null" json:"total_cost"`
	CounterpartyURL string          `gorm:"not null" json:"counterparty_url"`
	Status          string          `gorm:"type:varchar(20);not null;default:'confirming'" json:"status"`
	// A failed settlement has to be undone by the client. The message is repeated
	// at NextReversalAt until the client has accepted it.
	ReversalStatus   string     `gorm:"type:varchar(10);not null;default:'';index" json:"reversal_status,omitempty"` // pending, accepted or abandoned
	ReversalAttempts int        `gorm:"not null;default:0" json:"reversal_attempts,omitempty"`
	NextReversalAt   *time.Time `json:"next_reversal_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// Ended reports whether nothing can change the outcome any more.
func (s *ProtocolSettlement) Ended() bool {
	return s.Status == SettlementSettled || s.Status == SettlementFailed
}
