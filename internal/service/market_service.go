package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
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
	// ErrReferenceConflict means that a bank used a reference for another order.
	ErrReferenceConflict = errors.New("this client_reference belongs to another order")
	ErrContractExpired   = errors.New("the contract has expired")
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

// OrderStatuses are the states of a bank's order.
var OrderStatuses = []string{"active", "partial", "filled", "cancelled"}

// checkTradable refuses contracts that have expired.
func checkTradable(db *gorm.DB, listingID uint64) error {
	var listing model.Listing
	if err := db.Select("id", "expired_at").First(&listing, listingID).Error; err != nil {
		return fmt.Errorf("load listing: %w", err)
	}
	if listing.ExpiredAt != nil {
		return ErrContractExpired
	}
	return nil
}

type ReserveResult struct {
	ReservationID   uint64          `json:"reservation_id"`
	ListingID       uint64          `json:"listing_id"`
	Direction       string          `json:"direction"`
	Ticker          string          `json:"ticker"`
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
	if err := orderbook.CheckLimits(quantity, nil, nil); err != nil {
		return nil, &validationError{err.Error(), ErrInvalidOrder}
	}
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
	result.Ticker = s.tickerOf(listingID)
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
	// ClientReference, if set, names the order for the bank, see PlaceOrder.
	ClientReference string `json:"client_reference"`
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
	ClientReference   string           `json:"client_reference"`
	ListingID         uint64           `json:"listing_id"`
	Ticker            string           `json:"ticker"`
	Status            string           `json:"status"`
	Direction         string           `json:"direction"`
	OrderType         string           `json:"order_type"`
	Quantity          int64            `json:"quantity"`
	FilledQuantity    int64            `json:"filled_quantity"`
	RemainingQuantity int64            `json:"remaining_quantity"`
	LimitValue        *decimal.Decimal `json:"limit_value,omitempty"`
	StopValue         *decimal.Decimal `json:"stop_value,omitempty"`
	Settles           bool             `json:"-"` // its fills are settled with the bank
	Fills             []FillResult     `json:"fills"`
	TotalFilledCost   string           `json:"total_filled_cost"`
	SecuritiesDelta   string           `json:"securities_delta"`
	CostDelta         string           `json:"cost_delta"`
}

// errPlacedBefore rolls back an order whose reference exists already.
var errPlacedBefore = errors.New("an order with this reference exists")

// PlaceOrder places a bank's order and matches it. An order with a client
// reference is placed only once: if the bank sends it again, it gets the order
// that exists, and repeated is true.
func (s *MarketService) PlaceOrder(bankID uint64, req PlaceOrderRequest) (result *BankOrderResult, repeated bool, err error) {
	if err := req.Validate(); err != nil {
		return nil, false, err
	}
	order := &model.BankOrder{
		BankID: bankID, ListingID: req.ListingID, Direction: req.Direction, OrderType: req.OrderType, Quantity: req.Quantity,
		LimitValue: req.LimitValue, StopValue: req.StopValue, AllOrNone: req.AllOrNone, CallbackURL: req.CallbackURL, Status: "active",
	}
	if req.ClientReference != "" {
		order.ClientReference = &req.ClientReference
	}
	entry := &model.OrderBookEntry{
		ListingID: req.ListingID, Direction: "bid", OrderType: req.OrderType, Price: req.LimitValue, StopPrice: req.StopValue,
		Quantity: req.Quantity, RemainingQuantity: req.Quantity, AllOrNone: req.AllOrNone, Settles: req.CallbackURL != "", Status: "active",
	}
	if req.Direction == "sell" {
		entry.Direction = "ask"
	}
	// Order, book entry and fills are stored together or not at all, so an order
	// that was refused or interrupted can be sent again.
	_, _, err = s.engine.SubmitOrderWith(entry, func(tx *gorm.DB) error {
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(order)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 0 {
			return errPlacedBefore
		}
		entry.BankOrderID = &order.ID
		return checkTradable(tx, req.ListingID)
	})
	if errors.Is(err, errPlacedBefore) {
		existing, err := s.bankOrderRepo.GetByReference(bankID, req.ClientReference)
		if err != nil {
			return nil, false, err
		}
		if !sameOrder(existing, order) {
			return nil, false, ErrReferenceConflict
		}
		result, err = s.GetOrder(bankID, existing.ID)
		return result, true, err
	}
	if err != nil {
		return nil, false, err
	}
	result, err = s.GetOrder(bankID, order.ID)
	return result, false, err
}

// sameOrder reports whether a bank asked for the same thing twice.
func sameOrder(a, b *model.BankOrder) bool {
	same := func(x, y *decimal.Decimal) bool {
		return (x == nil && y == nil) || (x != nil && y != nil && x.Round(8).Equal(y.Round(8)))
	}
	return a.ListingID == b.ListingID && a.Direction == b.Direction && a.OrderType == b.OrderType && a.Quantity == b.Quantity &&
		same(a.LimitValue, b.LimitValue) && same(a.StopValue, b.StopValue) && a.AllOrNone == b.AllOrNone && a.CallbackURL == b.CallbackURL
}

// GetOrder returns a bank order with fills and computed deltas.
func (s *MarketService) GetOrder(bankID, orderID uint64) (*BankOrderResult, error) {
	order, err := s.bankOrderRepo.GetByID(orderID)
	if err != nil {
		return nil, err
	}
	if order.BankID != bankID {
		return nil, errors.New("order does not belong to this bank")
	}
	results, err := s.describe([]model.BankOrder{*order})
	if err != nil {
		return nil, err
	}
	return &results[0], nil
}

// ListOrders returns a page of a bank's orders on an exchange, newest first, and
// how many there are.
func (s *MarketService) ListOrders(bankID, exchangeID uint64, filters repository.BankOrderFilters, page, perPage int) ([]BankOrderResult, int64, error) {
	if filters.Status != "" && !slices.Contains(OrderStatuses, filters.Status) {
		return nil, 0, &validationError{"status must be " + strings.Join(OrderStatuses, ", "), ErrInvalidOrder}
	}
	orders, total, err := s.bankOrderRepo.List(bankID, exchangeID, filters, page, perPage)
	if err != nil {
		return nil, 0, err
	}
	results, err := s.describe(orders)
	return results, total, err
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

// describe returns orders with their tickers and fills. The number of queries does
// not depend on the number of orders.
func (s *MarketService) describe(orders []model.BankOrder) ([]BankOrderResult, error) {
	results := make([]BankOrderResult, 0, len(orders))
	if len(orders) == 0 {
		return results, nil
	}
	ids, listingIDs := make([]uint64, len(orders)), make([]uint64, len(orders))
	for i, o := range orders {
		ids[i], listingIDs[i] = o.ID, o.ListingID
	}
	fills, err := s.bankOrderRepo.Fills(ids)
	if err != nil {
		return nil, err
	}
	var listings []model.Listing
	if err := s.db.Where("id IN ?", listingIDs).Find(&listings).Error; err != nil {
		return nil, err
	}
	tickers, err := repository.NewListingRepository(s.db).Tickers(listings...)
	if err != nil {
		return nil, err
	}
	for i := range orders {
		results = append(results, buildOrderResult(&orders[i], tickers[orders[i].ListingID], fills[orders[i].ID]))
	}
	return results, nil
}

// buildOrderResult constructs the result with computed deltas.
func buildOrderResult(order *model.BankOrder, ticker string, dbFills []model.BankOrderFill) BankOrderResult {
	totalCost := decimal.Zero
	fills := make([]FillResult, 0, len(dbFills))
	for _, f := range dbFills {
		totalCost = totalCost.Add(f.TotalCost)
		fills = append(fills, FillResult{TradeID: f.TradeID, Price: f.Price, Quantity: f.Quantity, TotalCost: f.TotalCost, FilledAt: f.FilledAt})
	}
	securitiesDelta := fmt.Sprintf("+%d", order.FilledQuantity)
	costDelta := fmt.Sprintf("-%s", totalCost.StringFixed(2))
	if order.Direction == "sell" {
		securitiesDelta = fmt.Sprintf("-%d", order.FilledQuantity)
		costDelta = fmt.Sprintf("+%s", totalCost.StringFixed(2))
	}
	reference := ""
	if order.ClientReference != nil {
		reference = *order.ClientReference
	}
	return BankOrderResult{
		OrderID:           order.ID,
		ClientReference:   reference,
		ListingID:         order.ListingID,
		Ticker:            ticker,
		Status:            order.Status,
		Direction:         order.Direction,
		OrderType:         order.OrderType,
		Quantity:          order.Quantity,
		FilledQuantity:    order.FilledQuantity,
		RemainingQuantity: order.Quantity - order.FilledQuantity,
		LimitValue:        order.LimitValue,
		StopValue:         order.StopValue,
		Settles:           order.CallbackURL != "",
		Fills:             fills,
		TotalFilledCost:   totalCost.StringFixed(2),
		SecuritiesDelta:   securitiesDelta,
		CostDelta:         costDelta,
	}
}

// tickerOf returns the ticker of a listing, or "" if it cannot be found.
func (s *MarketService) tickerOf(listingID uint64) string {
	var listing model.Listing
	if s.db.First(&listing, listingID).Error != nil {
		return ""
	}
	return repository.NewListingRepository(s.db).Ticker(&listing)
}
