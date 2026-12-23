package orderbook

import (
	"errors"
	"fmt"

	"github.com/shopspring/decimal"
)

// Limits of a single order. The columns for prices hold ten digits before the
// point and those for totals sixteen, so there is room for sums over very many
// orders at these limits: whatever is accepted can also be stored and added up.
const MaxQuantity = 1_000_000

var (
	MaxPrice = decimal.NewFromInt(1_000_000)
	MaxValue = decimal.NewFromInt(1_000_000_000) // price × quantity

	minPrice = decimal.New(1, -priceScale)
)

// ErrOutOfLimits marks an order that is too large.
var ErrOutOfLimits = errors.New("order out of limits")

// CheckLimits returns what is wrong with the size of an order. The prices are its
// limit and stop price, nil if it has none.
func CheckLimits(quantity int64, limit, stop *decimal.Decimal) error {
	if quantity > MaxQuantity {
		return fmt.Errorf("%w: quantity must be at most %d", ErrOutOfLimits, MaxQuantity)
	}
	for _, price := range []*decimal.Decimal{limit, stop} {
		if price != nil && (price.GreaterThan(MaxPrice) || price.Round(priceScale).LessThan(minPrice)) {
			return fmt.Errorf("%w: prices must be from %s to %s", ErrOutOfLimits, minPrice, MaxPrice)
		}
	}
	if limit != nil && limit.Mul(decimal.NewFromInt(quantity)).GreaterThan(MaxValue) {
		return fmt.Errorf("%w: price times quantity must be at most %s", ErrOutOfLimits, MaxValue)
	}
	return nil
}
