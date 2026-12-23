package model

import "github.com/shopspring/decimal"

// SimAgent is one simulated market participant. Cash uses 8 decimals, the same
// as prices, so price*quantity never has to be rounded and locks release exactly.
type SimAgent struct {
	ID            uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	Name          string          `gorm:"not null" json:"name"`
	Archetype     string          `gorm:"type:varchar(20);not null" json:"archetype"`
	CashBalance   decimal.Decimal `gorm:"type:numeric(24,8);not null" json:"cash_balance"`
	LockedCash    decimal.Decimal `gorm:"type:numeric(24,8);not null;default:0" json:"locked_cash"`
	RiskTolerance decimal.Decimal `gorm:"type:numeric(5,4);not null" json:"risk_tolerance"`
}

func (a *SimAgent) AvailableCash() decimal.Decimal {
	return a.CashBalance.Sub(a.LockedCash)
}
