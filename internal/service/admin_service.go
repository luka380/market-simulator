package service

import (
	"database/sql"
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

// ConservationReport compares what the agents own with what they should own.
type ConservationReport struct {
	TotalAgentCash    decimal.Decimal `json:"total_agent_cash"`
	ExpectedAgentCash decimal.Decimal `json:"expected_agent_cash"`
	TotalLockedCash   decimal.Decimal `json:"total_locked_cash"`
	TotalAvailCash    decimal.Decimal `json:"total_available_cash"`
	StocksByListing   []ListingUnits  `json:"stocks_by_listing"`
	ConservationOK    bool            `json:"conservation_ok"`
	// Problems says in words what is wrong, if anything is.
	Problems []string `json:"problems"`
}

// ListingUnits is what all agents together own of one listing.
type ListingUnits struct {
	ListingID      uint64 `json:"listing_id"`
	TotalHeld      int64  `json:"total_held"`
	Expected       int64  `json:"expected"`
	TotalLocked    int64  `json:"total_locked"`
	TotalAvailable int64  `json:"total_available"`
}

// ErrMarketNotReady means that the first start is still creating the market.
var ErrMarketNotReady = errors.New("the market is still being created")

// CheckConservation adds up the cash and units of all agents. They must match
// the totals of the first day plus everything clients brought in or took out
// since then, and nobody may have locked more than they own.
func (s *AdminService) CheckConservation() (*ConservationReport, error) {
	report := &ConservationReport{StocksByListing: []ListingUnits{}, Problems: []string{}}
	// All queries must see the market at the same moment, between two trades.
	var options []*sql.TxOptions
	tolerance := decimal.Zero
	if s.db.Name() == "postgres" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	} else {
		tolerance = decimal.New(1, -5) // SQLite adds decimals up as floats
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var totals []model.MarketTotal
		if err := tx.Order("listing_id").Find(&totals).Error; err != nil {
			return err
		}
		if len(totals) == 0 || totals[0].ListingID != 0 {
			return ErrMarketNotReady
		}
		report.ExpectedAgentCash = totals[0].Cash

		var cash struct{ Total, Locked decimal.Decimal }
		if err := tx.Model(&model.SimAgent{}).
			Select("COALESCE(SUM(cash_balance), 0) AS total, COALESCE(SUM(locked_cash), 0) AS locked").Scan(&cash).Error; err != nil {
			return err
		}
		report.TotalAgentCash, report.TotalLockedCash, report.TotalAvailCash = cash.Total, cash.Locked, cash.Total.Sub(cash.Locked)

		var held []ListingUnits
		if err := tx.Model(&model.SimAgentHolding{}).Select("listing_id, SUM(quantity) AS total_held, SUM(locked_quantity) AS total_locked").
			Group("listing_id").Order("listing_id").Find(&held).Error; err != nil {
			return err
		}
		expected := make(map[uint64]int64, len(totals))
		for _, t := range totals[1:] {
			expected[t.ListingID] = t.Units
		}
		for _, h := range held {
			h.Expected, h.TotalAvailable = expected[h.ListingID], h.TotalHeld-h.TotalLocked
			delete(expected, h.ListingID)
			report.StocksByListing = append(report.StocksByListing, h)
		}
		for _, t := range totals[1:] {
			if units := expected[t.ListingID]; units != 0 { // nobody has a holding of it
				report.StocksByListing = append(report.StocksByListing, ListingUnits{ListingID: t.ListingID, Expected: units})
			}
		}

		var agents, holdings int64
		if err := tx.Model(&model.SimAgent{}).Where("locked_cash < ? OR locked_cash > cash_balance + ?", tolerance.Neg(), tolerance).
			Count(&agents).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.SimAgentHolding{}).Where("locked_quantity < 0 OR locked_quantity > quantity").
			Count(&holdings).Error; err != nil {
			return err
		}
		if agents > 0 {
			report.problem("%d agents have locked more cash than they own", agents)
		}
		if holdings > 0 {
			report.problem("%d holdings have more units locked than owned", holdings)
		}
		return nil
	}, options...)
	if err != nil {
		return nil, err
	}
	if report.TotalAgentCash.Sub(report.ExpectedAgentCash).Abs().GreaterThan(tolerance) {
		report.problem("agents have %s in cash, expected %s", report.TotalAgentCash, report.ExpectedAgentCash)
	}
	for _, l := range report.StocksByListing {
		if l.TotalHeld != l.Expected {
			report.problem("agents have %d units of listing %d, expected %d", l.TotalHeld, l.ListingID, l.Expected)
		}
	}
	report.ConservationOK = len(report.Problems) == 0
	return report, nil
}

func (r *ConservationReport) problem(format string, args ...any) {
	r.Problems = append(r.Problems, fmt.Sprintf(format, args...))
}
