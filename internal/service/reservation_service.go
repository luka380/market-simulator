package service

import (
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

// The states of a reservation. When a client confirms, its reservation goes from
// pending to settling: the orders stay reserved and nothing is traded yet. Once
// stock and money have changed hands it becomes confirmed, which makes the
// trades. If that fails or takes too long it is cancelled and the orders are
// released.
//
// A reserved order can belong to a bank that wants its fills settled too. Then
// the trades are made, but the reservation stays settling until that bank has
// done its part as well.
const (
	statusPending   = "pending"
	statusSettling  = "settling"
	statusConfirmed = "confirmed"
	statusCancelled = "cancelled"
	statusExpired   = "expired"
)

// move describes a change of a reservation's state.
type move struct {
	from []string
	to   string
	// entry updates one reserved order, which it receives as it is released.
	entry func(tx *gorm.DB, res *model.Reservation, match *model.ReservationMatch, entry *model.OrderBookEntry) error
	// finish, if set, runs last in the transaction. It may change the reservation.
	finish func(tx *gorm.DB, res *model.Reservation) error
	// afterCommit, if set, runs while the listing is still locked.
	afterCommit func()
}

// moveReservation carries out a move in one transaction. The state is checked
// under the listing's lock, so of several concurrent attempts to confirm, cancel
// or release a reservation exactly one succeeds.
func (s *MarketService) moveReservation(bankID, reservationID uint64, m move) error {
	res, err := s.resRepo.GetByID(reservationID)
	if err != nil {
		return err
	}
	if res.BankID != bankID {
		return errors.New("reservation does not belong to this bank")
	}

	mu := s.engine.GetLock(res.ListingID)
	mu.Lock()
	defer mu.Unlock()

	book := s.engine.NewBookChanges()
	var publish func()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var reservation model.Reservation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&reservation, reservationID).Error; err != nil {
			return err
		}
		if !slices.Contains(m.from, reservation.Status) {
			if reservation.Status == statusExpired && (m.to == statusSettling || m.to == statusConfirmed) {
				return ErrReservationExpired
			}
			return fmt.Errorf("reservation status is %s, expected %s", reservation.Status, strings.Join(m.from, " or "))
		}
		if (m.to == statusSettling || m.to == statusConfirmed) && time.Now().After(reservation.ExpiresAt) {
			return ErrReservationExpired
		}
		reservation.Status = m.to

		var matches []model.ReservationMatch
		if err := tx.Where("reservation_id = ?", reservationID).Order("id ASC").Find(&matches).Error; err != nil {
			return err
		}
		var returned []uint64
		for i := range matches {
			var entry model.OrderBookEntry
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&entry, matches[i].OrderBookEntryID).Error; err != nil {
				return err
			}
			// What a trade leaves unfilled is available again.
			if entry.Status, err = statusAfterReservation(tx, &entry); err != nil {
				return err
			}
			entry.ReservedUntil = nil
			if err := m.entry(tx, &reservation, &matches[i], &entry); err != nil {
				return err
			}
			book.After(&entry) // it was reserved before, so not in the book
			returned = append(returned, entry.ID)
		}
		if m.finish != nil {
			if err := m.finish(tx, &reservation); err != nil {
				return err
			}
		}
		if err := repository.SaveVersioned(tx, &reservation); err != nil {
			return err
		}
		publish, err = s.engine.Return(tx, res.ListingID, returned, book)
		return err
	})
	if err != nil {
		return err
	}
	if m.afterCommit != nil {
		m.afterCommit()
	}
	publish()
	return nil
}

// statusAfterReservation is active, unless the order was cancelled while it was
// reserved, because its bank failed to settle another fill.
func statusAfterReservation(tx *gorm.DB, entry *model.OrderBookEntry) (string, error) {
	if entry.BankOrderID == nil {
		return "active", nil
	}
	var order model.BankOrder
	if err := tx.Select("id", "status").First(&order, *entry.BankOrderID).Error; err != nil {
		return "", err
	}
	if order.Status == statusCancelled {
		return statusCancelled, nil
	}
	return "active", nil
}

// releaseEntry puts a reserved order back into the book.
func releaseEntry(tx *gorm.DB, _ *model.Reservation, _ *model.ReservationMatch, entry *model.OrderBookEntry) error {
	return repository.SaveVersioned(tx, entry)
}

// StartSettlement accepts a client's confirmation. The orders stay reserved for
// the client until the settlement ends with Confirm or FailSettlement, which
// has to happen within the timeout.
func (s *MarketService) StartSettlement(bankID, reservationID uint64, callbackURL string, timeout time.Duration) (*model.ProtocolSettlement, error) {
	res, _, err := s.GetReservation(bankID, reservationID)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().UTC().Add(timeout)
	settlement := &model.ProtocolSettlement{
		BankID:          bankID,
		ListingID:       res.ListingID,
		ReservationID:   &res.ID,
		Deadline:        &deadline,
		Direction:       res.Direction,
		Ticker:          s.tickerOf(res.ListingID),
		Quantity:        res.TotalQuantity,
		Price:           res.TotalPrice.DivRound(decimal.NewFromInt(res.TotalQuantity), 8), // average over all matches
		TotalCost:       res.TotalPrice,
		CounterpartyURL: callbackURL,
		Status:          model.SettlementConfirming,
	}
	err = s.moveReservation(bankID, reservationID, move{
		from: []string{statusPending}, to: statusSettling,
		entry: func(tx *gorm.DB, _ *model.Reservation, _ *model.ReservationMatch, entry *model.OrderBookEntry) error {
			entry.Status = "reserved"
			entry.ReservedUntil = &deadline
			return repository.SaveVersioned(tx, entry)
		},
		finish: func(tx *gorm.DB, res *model.Reservation) error {
			res.ExpiresAt = deadline
			if err := tx.Create(settlement).Error; err != nil {
				return err
			}
			settlement.GroupID = settlement.ID
			return tx.Model(settlement).UpdateColumn("group_id", settlement.ID).Error
		},
	})
	if err != nil {
		return nil, err
	}
	return settlement, nil
}

// Confirm finalizes a reservation after stock and money have changed hands: it
// creates the trades and settles the reserved orders exactly like a fill in the
// matching engine. It returns the settlements that ended with it. There are none
// yet if a bank on the other side still has to do its part.
func (s *MarketService) Confirm(bankID, reservationID uint64) ([]model.ProtocolSettlement, error) {
	var trades []model.Trade
	var legs []orderbook.Leg
	var opened, ended []model.ProtocolSettlement
	settling := false
	err := s.moveReservation(bankID, reservationID, move{
		from: []string{statusPending, statusSettling}, to: statusConfirmed,
		entry: func(tx *gorm.DB, res *model.Reservation, match *model.ReservationMatch, entry *model.OrderBookEntry) error {
			if len(trades) == 0 { // the first one: look at all of them
				var err error
				if settling, err = s.othersSettle(tx, res); err != nil {
					return err
				}
			}
			trade := model.Trade{
				ListingID: res.ListingID,
				// A reservation has no book entry of its own, so both sides
				// of the trade refer to the reserved entry.
				BuyEntryID:  entry.ID,
				SellEntryID: entry.ID,
				Price:       match.Price,
				Quantity:    match.Quantity,
				ExecutedAt:  time.Now(),
			}
			if err := tx.Create(&trade).Error; err != nil {
				return err
			}
			if err := s.engine.SettleFill(tx, entry, nil, &trade, settling); err != nil {
				return err
			}
			trades = append(trades, trade)
			legs = append(legs, orderbook.Leg{Trade: trade, Entries: []*model.OrderBookEntry{entry}})
			return nil
		},
		finish: func(tx *gorm.DB, res *model.Reservation) error {
			settlements := repository.NewProtocolSettlementRepository(tx)
			own, err := settlements.GetByReservationID(res.ID)
			if errors.Is(err, gorm.ErrRecordNotFound) && !settling {
				return nil // confirmed without the protocol
			}
			if err != nil {
				return err
			}
			if err := settlements.MarkDone(own); err != nil {
				return err
			}
			if settling {
				res.Status = statusSettling
				opened, err = s.engine.OpenSettlements(tx, own.GroupID, legs)
				return err
			}
			ended, err = settlements.EndGroup(own.GroupID, model.SettlementSettled)
			return err
		},
		afterCommit: func() {
			s.engine.PublishTrades(trades)
			s.engine.PublishSettlements(opened)
		},
	})
	return ended, err
}

// othersSettle reports whether the trades of a reservation have to wait for
// banks on the other side.
func (s *MarketService) othersSettle(tx *gorm.DB, res *model.Reservation) (bool, error) {
	var entries []model.OrderBookEntry
	err := tx.Where("id IN (?)", tx.Model(&model.ReservationMatch{}).Select("order_book_entry_id").
		Where("reservation_id = ?", res.ID)).Find(&entries).Error
	return slices.ContainsFunc(entries, func(e model.OrderBookEntry) bool { return s.engine.Settles(&e) }), err
}

// CompleteOrderSettlement records that a client has done its part for a fill of
// its order. If the other side of the trade has too, the trade becomes final. It
// returns the settlements that ended with it.
func (s *MarketService) CompleteOrderSettlement(settlement *model.ProtocolSettlement) (ended []model.ProtocolSettlement, err error) {
	mu := s.engine.GetLock(settlement.ListingID)
	mu.Lock()
	defer mu.Unlock()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		settlements := repository.NewProtocolSettlementRepository(tx)
		if err := settlements.MarkDone(settlement); err != nil {
			return err
		}
		waiting, err := settlements.Unfinished(settlement.GroupID)
		if err != nil || waiting {
			return err
		}
		if err := s.engine.ReleaseGroup(tx, settlement.GroupID); err != nil {
			return err
		}
		if ended, err = settlements.EndGroup(settlement.GroupID, model.SettlementSettled); err != nil {
			return err
		}
		return moveReservationsOf(tx, ended, statusConfirmed)
	})
	return ended, err
}

// moveReservationsOf gives the reservations of ended settlements their status.
func moveReservationsOf(tx *gorm.DB, settlements []model.ProtocolSettlement, status string) error {
	for _, settlement := range settlements {
		if settlement.ReservationID == nil {
			continue
		}
		var res model.Reservation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&res, *settlement.ReservationID).Error; err != nil {
			return err
		}
		res.Status = status
		if err := repository.SaveVersioned(tx, &res); err != nil {
			return err
		}
	}
	return nil
}

// FailSettlement ends a settlement that cannot succeed, with everything that
// depends on it. Before the trade of a reservation the reserved orders go back
// into the book. A trade that was made already is undone. It returns the
// settlements that failed, whose clients have to undo what they received.
func (s *MarketService) FailSettlement(settlement *model.ProtocolSettlement) ([]model.ProtocolSettlement, error) {
	if settlement.ReservationID != nil {
		return s.releaseReservation(settlement)
	}
	mu := s.engine.GetLock(settlement.ListingID)
	mu.Lock()
	defer mu.Unlock()

	var ended []model.ProtocolSettlement
	var orders []model.BankOrder
	var publish func()
	book := s.engine.NewBookChanges()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		settlements := repository.NewProtocolSettlementRepository(tx)
		// Only a client that did not do its part loses its order.
		unfinished, err := settlements.UnfinishedOrders(settlement.GroupID, settlement.ID)
		if err != nil {
			return err
		}
		var returned []uint64
		if orders, returned, err = s.engine.ReverseGroup(tx, settlement.GroupID, unfinished, book); err != nil {
			return err
		}
		if ended, err = settlements.EndGroup(settlement.GroupID, model.SettlementFailed); err != nil {
			return err
		}
		if err := moveReservationsOf(tx, ended, statusCancelled); err != nil {
			return err
		}
		publish, err = s.engine.Return(tx, settlement.ListingID, returned, book)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, order := range orders {
		s.engine.PublishOrderStatus(order)
	}
	publish()
	return ended, nil
}

// releaseReservation ends a settlement of a reservation before any trade.
func (s *MarketService) releaseReservation(settlement *model.ProtocolSettlement) (ended []model.ProtocolSettlement, err error) {
	err = s.moveReservation(settlement.BankID, *settlement.ReservationID, move{
		from: []string{statusSettling}, to: statusCancelled, entry: releaseEntry,
		finish: func(tx *gorm.DB, _ *model.Reservation) error {
			settlements := repository.NewProtocolSettlementRepository(tx)
			current, err := settlements.GetByID(settlement.ID)
			if err != nil {
				return err
			}
			if current.Done {
				return repository.ErrSettlementEnded // the trades are made, and this client did its part
			}
			ended, err = settlements.EndGroup(settlement.GroupID, model.SettlementFailed)
			return err
		},
	})
	return ended, err
}

// Cancel restores reserved entries to active status. A client cannot cancel any
// more once it has confirmed.
func (s *MarketService) Cancel(bankID, reservationID uint64) error {
	return s.moveReservation(bankID, reservationID, move{from: []string{statusPending}, to: statusCancelled, entry: releaseEntry})
}

// ExpireReservations releases pending reservations that have passed their TTL.
func (s *MarketService) ExpireReservations() error {
	expired, err := s.resRepo.FindExpired(statusPending)
	if err != nil {
		return err
	}
	for _, res := range expired {
		m := move{from: []string{statusPending}, to: statusExpired, entry: releaseEntry}
		if err := s.moveReservation(res.BankID, res.ID, m); err != nil {
			log.Printf("WARN: expire reservation %d: %v", res.ID, err)
			continue
		}
		if s.onReservationExpired != nil {
			res.Status = statusExpired
			s.onReservationExpired(res)
		}
	}
	return nil
}
