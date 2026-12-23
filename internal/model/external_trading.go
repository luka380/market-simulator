package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// The simulated agents can trade on external exchanges. There they are clients:
// what they own and do is stored in these tables, not in those of the simulated
// exchanges.

// ExternalHolding is what an agent owns on an external exchange.
type ExternalHolding struct {
	ID             uint64          `gorm:"primaryKey;autoIncrement"`
	AgentID        uint64          `gorm:"not null;uniqueIndex:idx_external_holding"`
	ExchangeID     uint64          `gorm:"not null;uniqueIndex:idx_external_holding"`
	Ticker         string          `gorm:"not null;uniqueIndex:idx_external_holding"`
	Quantity       int64           `gorm:"not null"`
	LockedQuantity int64           `gorm:"not null;default:0"` // offered or being sold
	AvgBuyPrice    decimal.Decimal `gorm:"type:numeric(18,8);not null"`
}

// The states of an ExternalOrder.
const (
	ExternalOrderOpen   = "open"
	ExternalOrderClosed = "closed" // everything that it had locked is released
)

// ExternalOrder is a limit order of an agent that waits on an external exchange.
// While it is open, it keeps cash or units locked for everything that is not
// settled yet.
type ExternalOrder struct {
	ID         uint64 `gorm:"primaryKey;autoIncrement"`
	AgentID    uint64 `gorm:"not null;index"`
	ExchangeID uint64 `gorm:"not null;index"`
	// Token is part of the callback address. Only the exchange knows it, so it
	// proves where a message comes from.
	Token string `gorm:"type:varchar(64);not null;uniqueIndex"`
	// RemoteID is the exchange's number of the order. It is missing if the
	// exchange has not answered.
	RemoteID  *uint64         `gorm:"index"`
	Ticker    string          `gorm:"not null"`
	Direction string          `gorm:"type:varchar(4);not null"` // "buy" or "sell"
	Price     decimal.Decimal `gorm:"type:numeric(18,8);not null"`
	Quantity  int64           `gorm:"not null"`
	Settled   int64           `gorm:"not null;default:0"` // units that were paid and delivered
	Status    string          `gorm:"type:varchar(10);not null;index"`
	ExpiresAt time.Time       `gorm:"not null"`       // then the order is cancelled
	NextTryAt time.Time       `gorm:"not null;index"` // when to look at it again
	CreatedAt time.Time
	UpdatedAt time.Time
}

// The states of an ExternalTrade.
const (
	ExternalTradeReserved = "reserved" // the exchange may not know yet that we confirm
	ExternalTradeAgreed   = "agreed"   // stock and money have to change hands
	ExternalTradeDone     = "done"     // the agent's part is done, the exchange has to agree
	ExternalTradeSettled  = "settled"
	ExternalTradeFailed   = "failed"
)

// ExternalTrade is one settlement with an external exchange: of a reservation,
// or of one fill of an ExternalOrder. The agent's cash or units stay locked until
// it ends. Only then do they change, together with what the agent receives.
type ExternalTrade struct {
	ID         uint64 `gorm:"primaryKey;autoIncrement"`
	AgentID    uint64 `gorm:"not null;index"`
	ExchangeID uint64 `gorm:"not null;index"`
	Token      string `gorm:"type:varchar(64);not null;index"` // see ExternalOrder
	// One of the next two is set.
	ReservationID *uint64 `gorm:"index"` // the exchange's number
	OrderID       *uint64 `gorm:"index;uniqueIndex:idx_external_fill"`
	SettlementID  *uint64 `gorm:"uniqueIndex:idx_external_fill"` // the exchange's number, if it gave one
	Ticker        string  `gorm:"not null"`
	Direction     string  `gorm:"type:varchar(4);not null"`
	// Quantity and Price are zero while only the payment for a sale is known.
	Quantity  int64           `gorm:"not null"`
	Price     decimal.Decimal `gorm:"type:numeric(18,8);not null"`
	TotalCost decimal.Decimal `gorm:"type:numeric(24,8);not null"`
	Received  bool            `gorm:"not null;default:false"` // the exchange has done its part
	Status    string          `gorm:"type:varchar(10);not null;index"`
	Attempts  int             `gorm:"not null;default:0"`
	NextTryAt time.Time       `gorm:"not null;index"` // when to look at it again
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Ended reports whether nothing can change the outcome any more.
func (t *ExternalTrade) Ended() bool {
	return t.Status == ExternalTradeSettled || t.Status == ExternalTradeFailed
}
