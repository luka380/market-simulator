package protocol

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
)

type ProtocolStock struct {
	Ticker string          `json:"ticker"`
	Name   string          `json:"name"`
	Sector string          `json:"sector"`
	Price  decimal.Decimal `json:"price"`
	High   decimal.Decimal `json:"high"`
	Low    decimal.Decimal `json:"low"`
	Volume int64           `json:"volume"`
	Change decimal.Decimal `json:"change"`
}

type ProtocolListing struct {
	ListingID    uint64          `json:"listing_id"`
	Ticker       string          `json:"ticker"`
	SecurityType string          `json:"security_type"`
	Price        decimal.Decimal `json:"price"`
	High         decimal.Decimal `json:"high"`
	Low          decimal.Decimal `json:"low"`
	Volume       int64           `json:"volume"`
	Change       decimal.Decimal `json:"change"`
}

type OrderBookLevel struct {
	Price         decimal.Decimal `json:"price"`
	TotalQuantity int64           `json:"total_quantity"`
}

type OrderBookResponse struct {
	ListingID   uint64           `json:"listing_id"`
	Ticker      string           `json:"ticker"`
	MarketPrice decimal.Decimal  `json:"market_price"`
	Spread      decimal.Decimal  `json:"spread"`
	Bids        []OrderBookLevel `json:"bids"`
	Asks        []OrderBookLevel `json:"asks"`
}

type CandlePoint struct {
	Open      float64   `json:"open"`
	High      float64   `json:"high"`
	Low       float64   `json:"low"`
	Close     float64   `json:"close"`
	Volume    int64     `json:"volume"`
	Timestamp time.Time `json:"timestamp"`
}

type ReserveRequest struct {
	Ticker    string `json:"ticker" binding:"required"`
	Direction string `json:"direction" binding:"required"`
	Quantity  int64  `json:"quantity" binding:"required"`
}

type ReserveMatch struct {
	Price    decimal.Decimal `json:"price"`
	Quantity int64           `json:"quantity"`
}

type ReserveResponse struct {
	ReservationID uint64          `json:"reservation_id"`
	Direction     string          `json:"direction"`
	Ticker        string          `json:"ticker"`
	ListingID     uint64          `json:"listing_id"`
	Quantity      int64           `json:"quantity"`
	Price         decimal.Decimal `json:"price"`
	TotalCost     decimal.Decimal `json:"total_cost"`
	ExpiresAt     time.Time       `json:"expires_at"`
	Matches       []ReserveMatch  `json:"matches"`
	// What the client's own books change by if it confirms, for example "+50" and "-7666.25".
	SecuritiesDelta string `json:"securities_delta"`
	CostDelta       string `json:"cost_delta"`
}

type ConfirmRequest struct {
	CallbackURL string `json:"callback_url" binding:"required"`
}

type OrderRequest struct {
	Ticker      string           `json:"ticker" binding:"required"`
	Direction   string           `json:"direction" binding:"required"`
	OrderType   string           `json:"order_type" binding:"required"`
	Quantity    int64            `json:"quantity" binding:"required"`
	LimitValue  *decimal.Decimal `json:"limit_value"`
	StopValue   *decimal.Decimal `json:"stop_value"`
	AllOrNone   bool             `json:"all_or_none"`
	CallbackURL string           `json:"callback_url"`
}

type OrderFill struct {
	Price     decimal.Decimal `json:"price"`
	Quantity  int64           `json:"quantity"`
	TotalCost decimal.Decimal `json:"total_cost"`
	FilledAt  time.Time       `json:"filled_at"`
}

type OrderResponse struct {
	OrderID           uint64           `json:"order_id"`
	Status            string           `json:"status"`
	Direction         string           `json:"direction"`
	OrderType         string           `json:"order_type"`
	Ticker            string           `json:"ticker"`
	ListingID         uint64           `json:"listing_id"`
	Quantity          int64            `json:"quantity"`
	FilledQuantity    int64            `json:"filled_quantity"`
	RemainingQuantity int64            `json:"remaining_quantity"`
	LimitValue        *decimal.Decimal `json:"limit_value,omitempty"`
	StopValue         *decimal.Decimal `json:"stop_value,omitempty"`
	Fills             []OrderFill      `json:"fills"`
	// Settlements belong to the fills. There are none without a callback_url.
	Settlements     []SettlementState `json:"settlements,omitempty"`
	TotalFilledCost string            `json:"total_filled_cost"`
	// What all fills together change in the client's own books.
	SecuritiesDelta string `json:"securities_delta"`
	CostDelta       string `json:"cost_delta"`
}

// SettlementState says how far a settlement is. The status is one of the
// model.Settlement constants.
type SettlementState struct {
	SettlementID uint64          `json:"settlement_id"`
	Status       string          `json:"status"`
	Quantity     int64           `json:"quantity"`
	Price        decimal.Decimal `json:"price"`
	TotalCost    decimal.Decimal `json:"total_cost"`
}

// ReservationMatchResponse is one reserved order.
type ReservationMatchResponse struct {
	EntryID  uint64          `json:"entry_id"`
	Price    decimal.Decimal `json:"price"`
	Quantity int64           `json:"quantity"`
}

// ReservationResponse describes a reservation. Settlement is missing until the
// client has confirmed.
type ReservationResponse struct {
	Reservation  model.Reservation          `json:"reservation"`
	Matches      []ReservationMatchResponse `json:"matches"`
	Ticker       string                     `json:"ticker"`
	ExchangeName string                     `json:"exchange_name"`
	Settlement   *SettlementState           `json:"settlement,omitempty"`
}

type CancelOrderResponse struct {
	Status             string `json:"status"`
	FilledQuantity     int64  `json:"filled_quantity"`
	RemainingCancelled int64  `json:"remaining_cancelled"`
}

// SettlementReference says what a message about stock or money belongs to: a
// reservation or an order. An order can have several fills, each with a
// settlement of its own.
type SettlementReference struct {
	ReservationID *uint64 `json:"reservation_id"`
	OrderID       *uint64 `json:"order_id"`
	SettlementID  *uint64 `json:"settlement_id,omitempty"`
}

type ReceiveStockRequest struct {
	SettlementReference
	Ticker    string          `json:"ticker" binding:"required"`
	Quantity  int64           `json:"quantity" binding:"required"`
	Price     decimal.Decimal `json:"price" binding:"required"`
	TotalCost decimal.Decimal `json:"total_cost" binding:"required"`
	Type      string          `json:"type" binding:"required"`
}

type ReceivePaymentRequest struct {
	SettlementReference
	Amount   decimal.Decimal `json:"amount" binding:"required"`
	Currency string          `json:"currency" binding:"required"`
	Type     string          `json:"type" binding:"required"`
}

type SettlementResponse struct {
	Status string `json:"status"`
}

type OrderFillWebhook struct {
	OrderID           uint64    `json:"order_id"`
	Fill              OrderFill `json:"fill"`
	OrderStatus       string    `json:"order_status"`
	FilledQuantity    int64     `json:"filled_quantity"`
	RemainingQuantity int64     `json:"remaining_quantity"`
}
