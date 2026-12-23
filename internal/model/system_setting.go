package model

type SystemSetting struct {
	ID    uint64 `gorm:"primaryKey;autoIncrement" json:"id"`
	Key   string `gorm:"uniqueIndex;not null" json:"key"`
	Value string `gorm:"not null" json:"value"`
}

// The keys of the switches that let agents trade on external exchanges.
const (
	SettingExternalBuy  = "agent_external_buy_enabled"
	SettingExternalSell = "agent_external_sell_enabled"
)
