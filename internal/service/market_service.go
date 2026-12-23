package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
)

type MarketService struct {
	engine        *orderbook.Engine
	db            *gorm.DB
	resRepo       *repository.ReservationRepository
	bankOrderRepo *repository.BankOrderRepository
	resTTL        time.Duration

	onReservationExpired func(model.Reservation)
}

var (
	// ErrInsufficientLiquidity means that the order book holds fewer units than
	// a client wants to reserve.
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
	// ErrReservationExpired means that the client confirmed or paid too late.
	ErrReservationExpired = errors.New("reservation has expired")
	errContractExpired    = errors.New("the contract has expired")
)

func NewMarketService(
	engine *orderbook.Engine,
	db *gorm.DB,
	resRepo *repository.ReservationRepository,
	bankOrderRepo *repository.BankOrderRepository,
	resTTL time.Duration,
) *MarketService {
	return &MarketService{
		engine:        engine,
		db:            db,
		resRepo:       resRepo,
		bankOrderRepo: bankOrderRepo,
		resTTL:        resTTL,
	}
}

// OnReservationExpired registers a listener for reservations that ran out before
// they were confirmed. Call it before StartExpiryLoop.
func (s *MarketService) OnReservationExpired(listener func(model.Reservation)) {
	s.onReservationExpired = listener
}

// checkTradable refuses contracts that have expired.
func checkTradable(db *gorm.DB, listingID uint64) error {
	var listing model.Listing
	if err := db.Select("id", "expired_at").First(&listing, listingID).Error; err != nil {
		return fmt.Errorf("load listing: %w", err)
	}
	if listing.ExpiredAt != nil {
		return errContractExpired
	}
	return nil
}

type ReserveResult struct {
	ReservationID   uint64          `json:"reservation_id"`
	ListingID       uint64          `json:"listing_id"`
	Direction       string          `json:"direction"`
	Ticker          string          `json:"ticker"`
	ExchangeName    string          `json:"exchange_name"`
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
	book := s.engine.NewBookChanges()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := checkTradable(tx, listingID); err != nil {
			return err
		}
		incoming := "bid"
		if direction == "sell" {
			incoming = "ask"
		}
		opposites, err := s.engine.Matchable(tx, listingID, incoming, nil)
		if err != nil {
			return err
		}
		fills, available := orderbook.PlanFills(opposites, quantity)
		if available < quantity {
			return fmt.Errorf("%w: need %d, available %d", ErrInsufficientLiquidity, quantity, available)
		}

		// Create reservation
		expiresAt := time.Now().Add(s.resTTL)
		reservation := &model.Reservation{
			BankID:        bankID,
			ListingID:     listingID,
			Direction:     direction,
			TotalQuantity: quantity,
			TotalPrice:    decimal.Zero, // calculated below
			Status:        statusPending,
			ExpiresAt:     expiresAt,
		}
		if err := tx.Create(reservation).Error; err != nil {
			return err
		}

		// Match and reserve entries
		totalPrice := decimal.Zero
		var matches []MatchResult

		for _, f := range fills {
			opp, matchQty := f.Entry, f.Quantity

			// Mark entry as reserved
			book.Before(opp)
			opp.Status = "reserved"
			opp.ReservedUntil = &expiresAt
			if err := repository.SaveVersioned(tx, opp); err != nil {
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
		}

		// Update reservation total
		reservation.TotalPrice = totalPrice
		if err := repository.SaveVersioned(tx, reservation); err != nil {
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
			ListingID:       listingID,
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
	if err != nil {
		return nil, err
	}
	book.Publish(listingID)
	result.Ticker, result.ExchangeName = s.resolveListing(listingID)
	return result, nil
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

type PlaceOrderRequest struct {
	ListingID  uint64           `json:"listing_id"`
	Direction  string           `json:"direction"`
	OrderType  string           `json:"order_type"`
	Quantity   int64            `json:"quantity"`
	LimitValue *decimal.Decimal `json:"limit_value"`
	StopValue  *decimal.Decimal `json:"stop_value"`
	AllOrNone  bool             `json:"all_or_none"`
	// CallbackURL, if set, is told about every fill of the order, and every fill
	// is settled with the bank there.
	CallbackURL string `json:"callback_url"`
}

type FillResult struct {
	TradeID   uint64          `json:"trade_id"`
	Price     decimal.Decimal `json:"price"`
	Quantity  int64           `json:"quantity"`
	TotalCost decimal.Decimal `json:"total_cost"`
	FilledAt  time.Time       `json:"filled_at"`
}

type BankOrderResult struct {
	OrderID           uint64           `json:"order_id"`
	BankID            uint64           `json:"bank_id"`
	ListingID         uint64           `json:"listing_id"`
	Ticker            string           `json:"ticker"`
	ExchangeName      string           `json:"exchange_name"`
	Status            string           `json:"status"`
	Direction         string           `json:"direction"`
	OrderType         string           `json:"order_type"`
	Quantity          int64            `json:"quantity"`
	FilledQuantity    int64            `json:"filled_quantity"`
	RemainingQuantity int64            `json:"remaining_quantity"`
	LimitValue        *decimal.Decimal `json:"limit_value,omitempty"`
	StopValue         *decimal.Decimal `json:"stop_value,omitempty"`
	AllOrNone         bool             `json:"all_or_none"`
	Fills             []FillResult     `json:"fills"`
	TotalFilledCost   string           `json:"total_filled_cost"`
	SecuritiesDelta   string           `json:"securities_delta"`
	CostDelta         string           `json:"cost_delta"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

// PlaceOrder creates a BankOrder + OrderBookEntry, runs matching, records fills.
func (s *MarketService) PlaceOrder(bankID uint64, req PlaceOrderRequest) (*BankOrderResult, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	if err := checkTradable(s.db, req.ListingID); err != nil {
		return nil, err
	}

	// 1. Create BankOrder record
	bankOrder := &model.BankOrder{
		BankID:         bankID,
		ListingID:      req.ListingID,
		Direction:      req.Direction,
		OrderType:      req.OrderType,
		Quantity:       req.Quantity,
		FilledQuantity: 0,
		LimitValue:     req.LimitValue,
		StopValue:      req.StopValue,
		AllOrNone:      req.AllOrNone,
		CallbackURL:    req.CallbackURL,
		Status:         "active",
	}
	if err := s.bankOrderRepo.Create(bankOrder); err != nil {
		return nil, err
	}

	// 2. Create OrderBookEntry with bank_order_id set
	// Map direction: "buy" -> "bid", "sell" -> "ask"
	direction := "bid"
	if req.Direction == "sell" {
		direction = "ask"
	}
	entry := &model.OrderBookEntry{
		ListingID:         req.ListingID,
		Direction:         direction,
		OrderType:         req.OrderType,
		Price:             req.LimitValue,
		StopPrice:         req.StopValue,
		Quantity:          req.Quantity,
		RemainingQuantity: req.Quantity,
		AllOrNone:         req.AllOrNone,
		BankOrderID:       &bankOrder.ID,
		Settles:           req.CallbackURL != "",
		Status:            "active",
	}

	// 3. Submit to the matching engine, which also records fills on the order
	if _, _, err := s.engine.SubmitOrder(entry); err != nil {
		bankOrder.Status = "cancelled"
		if uerr := s.bankOrderRepo.Update(bankOrder); uerr != nil {
			log.Printf("WARN: cancel rejected bank order %d: %v", bankOrder.ID, uerr)
		}
		return nil, err
	}

	return s.GetOrder(bankID, bankOrder.ID)
}

// GetOrder returns a bank order with fills and computed deltas.
func (s *MarketService) GetOrder(bankID, orderID uint64) (*BankOrderResult, error) {
	order, dbFills, err := s.bankOrderRepo.GetByIDWithFills(orderID)
	if err != nil {
		return nil, err
	}
	if order.BankID != bankID {
		return nil, errors.New("order does not belong to this bank")
	}

	totalCost := decimal.Zero
	var fills []FillResult
	for _, f := range dbFills {
		totalCost = totalCost.Add(f.TotalCost)
		fills = append(fills, FillResult{
			TradeID:   f.TradeID,
			Price:     f.Price,
			Quantity:  f.Quantity,
			TotalCost: f.TotalCost,
			FilledAt:  f.FilledAt,
		})
	}

	return s.buildOrderResult(order, fills, totalCost), nil
}

// CancelOrder cancels the unfilled portion of a bank order.
func (s *MarketService) CancelOrder(bankID, orderID uint64) error {
	order, err := s.bankOrderRepo.GetByID(orderID)
	if err != nil {
		return err
	}
	if order.BankID != bankID {
		return errors.New("order does not belong to this bank")
	}

	mu := s.engine.GetLock(order.ListingID)
	mu.Lock()
	defer mu.Unlock()

	book := s.engine.NewBookChanges()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Re-read under the lock: the order may have been filled meanwhile.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(order, orderID).Error; err != nil {
			return err
		}
		if order.Status == "filled" || order.Status == "cancelled" {
			return fmt.Errorf("order is already %s", order.Status)
		}

		var entries []model.OrderBookEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("bank_order_id = ? AND status IN ('active','reserved')", orderID).Find(&entries).Error; err != nil {
			return err
		}
		for i := range entries {
			if entries[i].Status == "reserved" {
				return errors.New("order is reserved by a buyer or seller, try again after the reservation ends")
			}
			book.Before(&entries[i])
			entries[i].Status = "cancelled"
			if err := repository.SaveVersioned(tx, &entries[i]); err != nil {
				return err
			}
		}
		order.Status = "cancelled"
		return repository.SaveVersioned(tx, order)
	})
	if err != nil {
		return err
	}
	book.Publish(order.ListingID)
	s.engine.PublishOrderStatus(*order)
	return nil
}

// StartExpiryLoop periodically expires pending reservations that have passed their TTL.
func (s *MarketService) StartExpiryLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := s.ExpireReservations(); err != nil {
				log.Printf("WARN: expire reservations: %v", err)
			}
		case <-ctx.Done():
			return
		}
	}
}

// buildOrderResult constructs the result with computed deltas.
func (s *MarketService) buildOrderResult(order *model.BankOrder, fills []FillResult, totalCost decimal.Decimal) *BankOrderResult {
	securitiesDelta := fmt.Sprintf("+%d", order.FilledQuantity)
	costDelta := fmt.Sprintf("-%s", totalCost.StringFixed(2))
	if order.Direction == "sell" {
		securitiesDelta = fmt.Sprintf("-%d", order.FilledQuantity)
		costDelta = fmt.Sprintf("+%s", totalCost.StringFixed(2))
	}

	ticker, exchangeName := s.resolveListing(order.ListingID)

	return &BankOrderResult{
		OrderID:           order.ID,
		BankID:            order.BankID,
		ListingID:         order.ListingID,
		Ticker:            ticker,
		ExchangeName:      exchangeName,
		Status:            order.Status,
		Direction:         order.Direction,
		OrderType:         order.OrderType,
		Quantity:          order.Quantity,
		FilledQuantity:    order.FilledQuantity,
		RemainingQuantity: order.Quantity - order.FilledQuantity,
		LimitValue:        order.LimitValue,
		StopValue:         order.StopValue,
		AllOrNone:         order.AllOrNone,
		Fills:             fills,
		TotalFilledCost:   totalCost.StringFixed(2),
		SecuritiesDelta:   securitiesDelta,
		CostDelta:         costDelta,
		CreatedAt:         order.CreatedAt,
		UpdatedAt:         order.UpdatedAt,
	}
}

// resolveListing looks up a listing by ID and resolves its ticker and exchange name.
func (s *MarketService) resolveListing(listingID uint64) (ticker, exchangeName string) {
	var listing model.Listing
	if s.db.First(&listing, listingID).Error != nil {
		return "", ""
	}
	ticker = repository.NewListingRepository(s.db).Ticker(&listing)
	var exch model.StockExchange
	if s.db.First(&exch, listing.ExchangeID).Error == nil {
		exchangeName = exch.Acronym
	}
	return
}
