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
	obRepo        *repository.OrderBookRepository
	resRepo       *repository.ReservationRepository
	bankOrderRepo *repository.BankOrderRepository
	resTTL        time.Duration
}

func NewMarketService(
	engine *orderbook.Engine,
	db *gorm.DB,
	obRepo *repository.OrderBookRepository,
	resRepo *repository.ReservationRepository,
	bankOrderRepo *repository.BankOrderRepository,
	resTTL time.Duration,
) *MarketService {
	return &MarketService{
		engine:        engine,
		db:            db,
		obRepo:        obRepo,
		resRepo:       resRepo,
		bankOrderRepo: bankOrderRepo,
		resTTL:        resTTL,
	}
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

		ticker, exchangeName := s.resolveListing(listingID)
		result = &ReserveResult{
			ReservationID:   reservation.ID,
			ListingID:       listingID,
			Direction:       direction,
			Ticker:          ticker,
			ExchangeName:    exchangeName,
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

type PlaceOrderRequest struct {
	ListingID  uint64           `json:"listing_id"`
	Direction  string           `json:"direction"`
	OrderType  string           `json:"order_type"`
	Quantity   int64            `json:"quantity"`
	LimitValue *decimal.Decimal `json:"limit_value"`
	StopValue  *decimal.Decimal `json:"stop_value"`
	AllOrNone  bool             `json:"all_or_none"`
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
		Status:            "active",
	}

	// 3. Submit to matching engine
	_, trades, err := s.engine.SubmitOrder(entry)
	if err != nil {
		return nil, err
	}

	// 4. For each trade: create BankOrderFill and update BankOrder
	totalFilled := int64(0)
	totalCost := decimal.Zero
	var fills []FillResult

	for _, trade := range trades {
		fillQty := trade.Quantity
		cost := trade.Price.Mul(decimal.NewFromInt(fillQty))
		totalFilled += fillQty
		totalCost = totalCost.Add(cost)

		fill := &model.BankOrderFill{
			BankOrderID: bankOrder.ID,
			TradeID:     trade.ID,
			Price:       trade.Price,
			Quantity:    fillQty,
			TotalCost:   cost,
			FilledAt:    trade.ExecutedAt,
		}
		if err := s.bankOrderRepo.CreateFill(fill); err != nil {
			return nil, err
		}
		fills = append(fills, FillResult{
			TradeID:   trade.ID,
			Price:     trade.Price,
			Quantity:  fillQty,
			TotalCost: cost,
			FilledAt:  trade.ExecutedAt,
		})

		// Update listing price after each trade
		_ = s.engine.UpdateListingPrice(trade.ListingID, trade.Price, trade.Quantity)
	}

	// 5. Update BankOrder status
	bankOrder.FilledQuantity = totalFilled
	if totalFilled >= req.Quantity {
		bankOrder.Status = "filled"
	} else if totalFilled > 0 {
		bankOrder.Status = "partial"
	}
	_ = s.bankOrderRepo.Update(bankOrder)

	return s.buildOrderResult(bankOrder, fills, totalCost), nil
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
	if order.Status == "filled" || order.Status == "cancelled" {
		return fmt.Errorf("order is already %s", order.Status)
	}

	// Cancel the corresponding order book entry
	var entry model.OrderBookEntry
	if err := s.db.Where("bank_order_id = ? AND status IN ('active')", orderID).First(&entry).Error; err == nil {
		entry.Status = "cancelled"
		s.db.Save(&entry)
	}

	order.Status = "cancelled"
	return s.bankOrderRepo.Update(order)
}

// ListOrders returns bank orders with filters.
func (s *MarketService) ListOrders(bankID uint64, filters repository.BankOrderFilters) ([]BankOrderResult, error) {
	orders, err := s.bankOrderRepo.ListByBank(bankID, filters)
	if err != nil {
		return nil, err
	}

	var results []BankOrderResult
	for _, order := range orders {
		fills, _ := s.bankOrderRepo.GetFillsByOrder(order.ID)
		totalCost := decimal.Zero
		var fillResults []FillResult
		for _, f := range fills {
			totalCost = totalCost.Add(f.TotalCost)
			fillResults = append(fillResults, FillResult{
				TradeID:   f.TradeID,
				Price:     f.Price,
				Quantity:  f.Quantity,
				TotalCost: f.TotalCost,
				FilledAt:  f.FilledAt,
			})
		}
		results = append(results, *s.buildOrderResult(&order, fillResults, totalCost))
	}

	return results, nil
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
	switch listing.SecurityType {
	case "stock":
		var stock model.Stock
		if s.db.First(&stock, listing.SecurityID).Error == nil {
			ticker = stock.Ticker
		}
	case "futures":
		var fc model.FuturesContract
		if s.db.First(&fc, listing.SecurityID).Error == nil {
			ticker = fc.Ticker
		}
	case "forex":
		var fp model.ForexPair
		if s.db.First(&fp, listing.SecurityID).Error == nil {
			ticker = fp.Ticker
		}
	case "option":
		var opt model.Option
		if s.db.First(&opt, listing.SecurityID).Error == nil {
			ticker = opt.Ticker
		}
	}
	var exch model.StockExchange
	if s.db.First(&exch, listing.ExchangeID).Error == nil {
		exchangeName = exch.Acronym
	}
	return
}
