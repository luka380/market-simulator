package model

import "github.com/shopspring/decimal"

// MarketTotal is what all agents together should own of one listing or, in the
// row with ListingID 0, in cash. It changes only when cash or units enter or
// leave the simulated market, so comparing it with the sum over the agents shows
// whether trading has lost or created anything.
type MarketTotal struct {
	ListingID uint64          `gorm:"primaryKey;autoIncrement:false"`
	Units     int64           `gorm:"not null;default:0"`
	Cash      decimal.Decimal `gorm:"type:numeric(24,8);not null;default:0"`
}

// All returns one value of every table's model, parents before children.
func All() []any {
	return []any{
		&StockExchange{}, &Stock{}, &FuturesContract{}, &ForexPair{}, &Option{},
		&Listing{}, &ListingDailyPrice{}, &OrderBookEntry{}, &Trade{},
		&SimAgent{}, &SimAgentHolding{}, &MarketTotal{}, &Bank{}, &BankOrder{}, &BankOrderFill{},
		&Reservation{}, &ReservationMatch{}, &SystemSetting{},
		&ExternalExchange{}, &ProtocolSettlement{}, &ExternalHolding{}, &ExternalOrder{}, &ExternalTrade{},
	}
}
