package service

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/orderbook"
)

// ErrInvalidOrder marks an order that was refused before it reached the book.
var ErrInvalidOrder = errors.New("invalid order")

// maxReference is the length of the longest client reference in characters, which
// is also how PostgreSQL counts the size of the column.
const maxReference = 64

// Validate checks an order the same way for every transport.
func (r PlaceOrderRequest) Validate() error {
	positive := func(v *decimal.Decimal) bool { return v != nil && v.IsPositive() }
	needsLimit := r.OrderType == "limit" || r.OrderType == "stop_limit"
	needsStop := r.OrderType == "stop" || r.OrderType == "stop_limit"

	var problem string
	switch {
	case r.Direction != "buy" && r.Direction != "sell":
		problem = "direction must be 'buy' or 'sell'"
	case r.OrderType != "market" && !needsLimit && !needsStop:
		problem = "order_type must be market, limit, stop, or stop_limit"
	case r.Quantity <= 0:
		problem = "quantity must be positive"
	case needsLimit && !positive(r.LimitValue):
		problem = "limit_value must be a positive price for limit and stop_limit orders"
	case needsStop && !positive(r.StopValue):
		problem = "stop_value must be a positive price for stop and stop_limit orders"
	case utf8.RuneCountInString(r.ClientReference) > maxReference:
		problem = fmt.Sprintf("client_reference must be at most %d characters", maxReference)
	default:
		if err := orderbook.CheckLimits(r.Quantity, r.LimitValue, r.StopValue); err != nil {
			problem = err.Error()
		}
	}
	if problem == "" {
		return nil
	}
	return &validationError{problem, ErrInvalidOrder}
}

// validationError shows only its message but still matches its kind.
type validationError struct {
	message string
	kind    error
}

func (e *validationError) Error() string { return e.message }
func (e *validationError) Unwrap() error { return e.kind }
