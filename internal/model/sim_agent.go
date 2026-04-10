package model

import "github.com/shopspring/decimal"

type SimAgent struct {
	ID            uint64          `gorm:"primaryKey;autoIncrement" json:"id"`
	Name          string          `gorm:"not null" json:"name"`
	Archetype     string          `gorm:"type:varchar(20);not null" json:"archetype"`
	CashBalance   decimal.Decimal `gorm:"type:numeric(18,4);not null" json:"cash_balance"`
	LockedCash    decimal.Decimal `gorm:"type:numeric(18,4);not null;default:0" json:"locked_cash"`
	RiskTolerance decimal.Decimal `gorm:"type:numeric(5,4);not null" json:"risk_tolerance"`
}

func (a *SimAgent) AvailableCash() decimal.Decimal {
	return a.CashBalance.Sub(a.LockedCash)
}
