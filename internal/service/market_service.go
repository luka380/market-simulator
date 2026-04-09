package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
)

type MarketService struct {
	engine  *orderbook.Engine
	db      *gorm.DB
	obRepo  *repository.OrderBookRepository
	resRepo *repository.ReservationRepository
	resTTL  time.Duration
}

func NewMarketService(
	engine *orderbook.Engine,
	db *gorm.DB,
	obRepo *repository.OrderBookRepository,
	resRepo *repository.ReservationRepository,
	resTTL time.Duration,
) *MarketService {
	return &MarketService{
		engine:  engine,
		db:      db,
		obRepo:  obRepo,
		resRepo: resRepo,
		resTTL:  resTTL,
	}
}

type ReserveResult struct {
	ReservationID   uint64          `json:"reservation_id"`
	Direction       string          `json:"direction"`
	TotalQuantity   int64           `json:"total_quantity"`
	TotalPrice      decimal.Decimal `json:"total_price"`
	ExpiresAt       time.Time       `json:"expires_at"`
	Matches         []MatchResult   `json:"matches"`
	SecuritiesDelta string          `json:"securities_delta"` // "+50" for buy, "-50" for sell
	CostDelta       string          `json:"cost_delta"`       // "-5000.00" for buy, "+5000.00" for sell
}

type MatchResult struct {
	EntryID  uint64          `json:"entry_id"`
	Price    decimal.Decimal `json:"price"`
	Quantity int64           `json:"quantity"`
}

// Reserve atomically matches and reserves order book entries for a bank.
// The bank gets a time window (TTL) to confirm or cancel.
func (s *MarketService) Reserve(bankID, listingID uint64, direction string, quantity int64) (*ReserveResult, error) {
	// Use the engine's per-listing lock
	mu := s.engine.GetLock(listingID)
	mu.Lock()
	defer mu.Unlock()

	var result *ReserveResult
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Find matchable opposing entries with SELECT FOR UPDATE
		var opposites []model.OrderBookEntry
		if direction == "buy" {
			// Buy: take from asks (cheapest first)
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", listingID).
				Order("price ASC, created_at ASC").
				Find(&opposites).Error
			if err != nil {
				return err
			}
		} else {
			// Sell: take from bids (highest first)
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", listingID).
				Order("price DESC, created_at ASC").
				Find(&opposites).Error
			if err != nil {
				return err
			}
		}

		// Check if enough quantity available
		totalAvailable := int64(0)
		for _, o := range opposites {
			totalAvailable += o.RemainingQuantity
		}
		if totalAvailable < quantity {
			return fmt.Errorf("insufficient liquidity: need %d, available %d", quantity, totalAvailable)
		}

		// Create reservation
		expiresAt := time.Now().Add(s.resTTL)
		reservation := &model.Reservation{
			BankID:        bankID,
			ListingID:     listingID,
			Direction:     direction,
			TotalQuantity: quantity,
			TotalPrice:    decimal.Zero, // calculated below
			Status:        "pending",
			ExpiresAt:     expiresAt,
		}
		if err := tx.Create(reservation).Error; err != nil {
			return err
		}

		// Match and reserve entries
		remaining := quantity
		totalPrice := decimal.Zero
		var matches []MatchResult

		for i := range opposites {
			if remaining <= 0 {
				break
			}
			opp := &opposites[i]
			matchQty := remaining
			if opp.RemainingQuantity < matchQty {
				matchQty = opp.RemainingQuantity
			}

			// Mark entry as reserved
			opp.Status = "reserved"
			opp.ReservedUntil = &expiresAt
			if err := tx.Save(opp).Error; err != nil {
				return err
			}

			// Create reservation match
			matchPrice := *opp.Price
			match := &model.ReservationMatch{
				ReservationID:    reservation.ID,
				OrderBookEntryID: opp.ID,
				Price:            matchPrice,
				Quantity:         matchQty,
			}
			if err := tx.Create(match).Error; err != nil {
				return err
			}

			cost := matchPrice.Mul(decimal.NewFromInt(matchQty))
			totalPrice = totalPrice.Add(cost)
			matches = append(matches, MatchResult{
				EntryID:  opp.ID,
				Price:    matchPrice,
				Quantity: matchQty,
			})
			remaining -= matchQty
		}

		// Update reservation total
		reservation.TotalPrice = totalPrice
		if err := tx.Save(reservation).Error; err != nil {
			return err
		}

		securitiesDelta := fmt.Sprintf("+%d", quantity)
		costDelta := fmt.Sprintf("-%s", totalPrice.StringFixed(2))
		if direction == "sell" {
			securitiesDelta = fmt.Sprintf("-%d", quantity)
			costDelta = fmt.Sprintf("+%s", totalPrice.StringFixed(2))
		}

		result = &ReserveResult{
			ReservationID:   reservation.ID,
			Direction:       direction,
			TotalQuantity:   quantity,
			TotalPrice:      totalPrice,
			ExpiresAt:       expiresAt,
			Matches:         matches,
			SecuritiesDelta: securitiesDelta,
			CostDelta:       costDelta,
		}
		return nil
	})

	return result, err
}

// Confirm finalizes a reservation — marks entries as filled, creates trades.
func (s *MarketService) Confirm(bankID, reservationID uint64) error {
	reservation, err := s.resRepo.GetByID(reservationID)
	if err != nil {
		return err
	}
	if reservation.BankID != bankID {
		return errors.New("reservation does not belong to this bank")
	}
	if reservation.Status != "pending" {
		return fmt.Errorf("reservation status is %s, expected pending", reservation.Status)
	}
	if time.Now().After(reservation.ExpiresAt) {
		return errors.New("reservation has expired")
	}

	mu := s.engine.GetLock(reservation.ListingID)
	mu.Lock()
	defer mu.Unlock()

	matches, err := s.resRepo.GetMatchesByReservation(reservationID)
	if err != nil {
		return err
	}

	return s.db.Transaction(func(tx *gorm.DB) error {
		for _, match := range matches {
			// Load the order book entry
			var entry model.OrderBookEntry
			if err := tx.First(&entry, match.OrderBookEntryID).Error; err != nil {
				return err
			}

			// Mark as filled
			entry.RemainingQuantity -= match.Quantity
			if entry.RemainingQuantity <= 0 {
				entry.Status = "filled"
			} else {
				entry.Status = "active" // partially filled, return to active
			}
			entry.ReservedUntil = nil
			if err := tx.Save(&entry).Error; err != nil {
				return err
			}

			// Create trade record
			trade := model.Trade{
				ListingID:  reservation.ListingID,
				Price:      match.Price,
				Quantity:   match.Quantity,
				ExecutedAt: time.Now(),
			}
			if reservation.Direction == "buy" {
				trade.SellEntryID = entry.ID
				// BuyEntryID: there's no separate buy entry for reservation, use entry.ID as placeholder.
				trade.BuyEntryID = entry.ID
			} else {
				trade.BuyEntryID = entry.ID
				trade.SellEntryID = entry.ID
			}
			if err := tx.Create(&trade).Error; err != nil {
				return err
			}
		}

		// Update reservation status
		reservation.Status = "confirmed"
		return tx.Save(reservation).Error
	})
}

// Cancel restores reserved entries to active status.
func (s *MarketService) Cancel(bankID, reservationID uint64) error {
	reservation, err := s.resRepo.GetByID(reservationID)
	if err != nil {
		return err
	}
	if reservation.BankID != bankID {
		return errors.New("reservation does not belong to this bank")
	}
	if reservation.Status != "pending" {
		return fmt.Errorf("reservation status is %s, expected pending", reservation.Status)
	}

	mu := s.engine.GetLock(reservation.ListingID)
	mu.Lock()
	defer mu.Unlock()

	matches, err := s.resRepo.GetMatchesByReservation(reservationID)
	if err != nil {
		return err
	}

	return s.db.Transaction(func(tx *gorm.DB) error {
		for _, match := range matches {
			var entry model.OrderBookEntry
			if err := tx.First(&entry, match.OrderBookEntryID).Error; err != nil {
				return err
			}
			entry.Status = "active"
			entry.ReservedUntil = nil
			if err := tx.Save(&entry).Error; err != nil {
				return err
			}
		}
		reservation.Status = "cancelled"
		return tx.Save(reservation).Error
	})
}

// ExpireReservations finds and cancels expired pending reservations.
func (s *MarketService) ExpireReservations() error {
	expired, err := s.resRepo.FindExpired()
	if err != nil {
		return err
	}
	for _, res := range expired {
		_ = s.Cancel(res.BankID, res.ID)
	}
	return nil
}

// GetReservation returns a reservation with its matches.
func (s *MarketService) GetReservation(bankID, reservationID uint64) (*model.Reservation, []model.ReservationMatch, error) {
	res, err := s.resRepo.GetByID(reservationID)
	if err != nil {
		return nil, nil, err
	}
	if res.BankID != bankID {
		return nil, nil, errors.New("reservation does not belong to this bank")
	}
	matches, err := s.resRepo.GetMatchesByReservation(reservationID)
	if err != nil {
		return nil, nil, err
	}
	return res, matches, nil
}
