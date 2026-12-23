package service

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type MarketStats struct {
	TotalListings      int64 `json:"total_listings"`
	TotalTrades        int64 `json:"total_trades"`
	TodaysVolume       int64 `json:"todays_volume"` // units traded this trading day
	ActiveOrders       int64 `json:"active_orders"`
	ActiveReservations int64 `json:"active_reservations"`
	TotalAgents        int64 `json:"total_agents"`
	RegisteredBanks    int64 `json:"registered_banks"`
}

type AdminService struct {
	db          *gorm.DB
	settingRepo *repository.SystemSettingRepository
	agentRepo   *repository.AgentRepository
}

func NewAdminService(db *gorm.DB, settingRepo *repository.SystemSettingRepository, agentRepo *repository.AgentRepository) *AdminService {
	return &AdminService{db: db, settingRepo: settingRepo, agentRepo: agentRepo}
}

func (s *AdminService) ToggleExchangeHours() (bool, error) {
	current, err := s.settingRepo.Get("exchange_hours_enabled")
	if err != nil {
		// Default to true, toggle to false
		_ = s.settingRepo.Set("exchange_hours_enabled", "false")
		return false, nil
	}
	newVal := current != "true"
	if err := s.settingRepo.Set("exchange_hours_enabled", strconv.FormatBool(newVal)); err != nil {
		return false, err
	}
	return newVal, nil
}

func (s *AdminService) SetSimulationSpeed(tickSeconds int) error {
	if tickSeconds < 1 || tickSeconds > 300 {
		return fmt.Errorf("tick seconds must be between 1 and 300")
	}
	return s.settingRepo.Set("simulation_tick_seconds", strconv.Itoa(tickSeconds))
}

func (s *AdminService) GetStats() (*MarketStats, error) {
	stats := &MarketStats{}

	s.db.Table("listings").Where("expired_at IS NULL").Count(&stats.TotalListings)
	s.db.Table("listings").Where("expired_at IS NULL").Select("COALESCE(SUM(volume), 0)").Scan(&stats.TodaysVolume)
	s.db.Table("trades").Count(&stats.TotalTrades)
	s.db.Table("order_book_entries").Where("status = 'active'").Count(&stats.ActiveOrders)
	s.db.Table("reservations").Where("status IN ('pending','settling')").Count(&stats.ActiveReservations)
	s.db.Table("sim_agents").Count(&stats.TotalAgents)
	s.db.Table("banks").Count(&stats.RegisteredBanks)

	return stats, nil
}

func (s *AdminService) ListAgents() ([]AgentSummary, error) {
	type result struct {
		Archetype string
		Count     int64
	}
	var results []result
	if err := s.db.Table("sim_agents").Select("archetype, count(*) as count").Group("archetype").Find(&results).Error; err != nil {
		return nil, err
	}
	var summaries []AgentSummary
	for _, r := range results {
		summaries = append(summaries, AgentSummary{Archetype: r.Archetype, Count: r.Count})
	}
	return summaries, nil
}

type AgentSummary struct {
	Archetype string `json:"archetype"`
	Count     int64  `json:"count"`
}

func (s *AdminService) GetFastMode() (float64, error) {
	val, err := s.settingRepo.Get("fast_mode_multiplier")
	if err != nil {
		return 1.0, nil
	}
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return 1.0, nil
	}
	return parsed, nil
}

func (s *AdminService) SetFastMode(multiplier float64) error {
	if multiplier < 0.1 || multiplier > 10.0 {
		return fmt.Errorf("multiplier must be between 0.1 and 10.0")
	}
	return s.settingRepo.Set("fast_mode_multiplier", strconv.FormatFloat(multiplier, 'f', 2, 64))
}

type ExternalTradingConfig struct {
	BuyEnabled  bool `json:"buy_enabled"`
	SellEnabled bool `json:"sell_enabled"`
}

// ErrExternalTradingUnsupported explains why agents cannot be sent to exchanges
// of banks. The simulator could reserve there, but it has no place for units
// that are listed elsewhere, and its callback routes cannot tell who delivers.
var ErrExternalTradingUnsupported = errors.New("agents cannot trade on external exchanges: the simulator does not support the settlement as a client")

func (s *AdminService) GetExternalTrading() *ExternalTradingConfig {
	return &ExternalTradingConfig{}
}

// SetExternalTrading accepts only what is the case anyway: both switched off.
func (s *AdminService) SetExternalTrading(buy, sell bool) (*ExternalTradingConfig, error) {
	if buy || sell {
		return nil, ErrExternalTradingUnsupported
	}
	return s.GetExternalTrading(), nil
}

type ConservationReport struct {
	TotalAgentCash  string `json:"total_agent_cash"`
	TotalLockedCash string `json:"total_locked_cash"`
	TotalAvailCash  string `json:"total_available_cash"`
	ConservationOK  bool   `json:"conservation_ok"`
}

func (s *AdminService) CheckConservation() (*ConservationReport, error) {
	var totalCash, totalLocked decimal.Decimal
	s.db.Model(&model.SimAgent{}).Select("COALESCE(SUM(cash_balance), 0)").Scan(&totalCash)
	s.db.Model(&model.SimAgent{}).Select("COALESCE(SUM(locked_cash), 0)").Scan(&totalLocked)
	return &ConservationReport{
		TotalAgentCash:  totalCash.StringFixed(2),
		TotalLockedCash: totalLocked.StringFixed(2),
		TotalAvailCash:  totalCash.Sub(totalLocked).StringFixed(2),
		ConservationOK:  totalLocked.GreaterThanOrEqual(decimal.Zero) && totalLocked.LessThanOrEqual(totalCash),
	}, nil
}
