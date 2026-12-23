package service

import (
	"context"
	"log"
	"time"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
)

// keepUnfilled is how long an agent's order that was cancelled without a trade
// is kept. Agents renew their quotes all the time, so these are by far the most
// orders, and nobody asks for them: only their owner could see them.
const keepUnfilled = time.Hour

// keepAgentTrades is how long trades between agents and their finished orders are
// kept, unless the retention time is shorter. The price history has what happened.
const keepAgentTrades = 24 * time.Hour

// deleteBatch limits how many rows one statement deletes, so that trading never
// waits long for it.
const deleteBatch = 2000

// child is a table whose rows belong to a row of another one, named by column.
type child struct {
	table  any
	column string
}

// RetentionService deletes trades, orders and reservations that ended long ago.
// Nothing that is still active, or that something active refers to, is deleted.
type RetentionService struct {
	db   *gorm.DB
	keep time.Duration
}

func NewRetentionService(db *gorm.DB, keep time.Duration) *RetentionService {
	return &RetentionService{db: db, keep: keep}
}

// Start deletes old rows now and then every hour until ctx ends.
func (s *RetentionService) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		deleted, err := s.DeleteUnfilled(ctx, time.Now().Add(-keepUnfilled))
		if err == nil && s.keep > 0 {
			var trades, old int64
			trades, err = s.DeleteAgentTrades(ctx, time.Now().Add(-min(s.keep, keepAgentTrades)))
			if err == nil {
				old, err = s.DeleteBefore(ctx, time.Now().Add(-s.keep))
			}
			deleted += trades + old
		}
		if err != nil {
			log.Printf("WARN: retention: %v", err)
		} else if deleted > 0 {
			log.Printf("retention: deleted %d finished orders, reservations and trades", deleted)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// DeleteBefore deletes what ended before the cutoff and returns how many rows
// that were. The order of the steps follows the references between the tables:
// a trade goes after the fills that name it, and a book entry last.
func (s *RetentionService) DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	cutoff = cutoff.UTC()
	db := s.db.WithContext(ctx)
	unsettled := func(column, parent string) *gorm.DB { // settlements that are open, new or still being reversed
		return db.Model(&model.ProtocolSettlement{}).Select("1").Where(column+" = "+parent).
			Where("status NOT IN ('settled','settlement_failed') OR reversal_status = 'pending' OR updated_at >= ?", cutoff)
	}
	unused := func(table any, column, parent string) *gorm.DB {
		return db.Model(table).Select("1").Where(column + " = " + parent)
	}
	return s.delete(db, []step{
		{
			old: db.Model(&model.BankOrder{}).Where("status IN ('filled','cancelled') AND updated_at < ?", cutoff).
				Where("NOT EXISTS (?)", unsettled("order_id", "bank_orders.id")),
			table: &model.BankOrder{}, children: []child{{&model.BankOrderFill{}, "bank_order_id"}, {&model.ProtocolSettlement{}, "order_id"}},
		},
		{
			old: db.Model(&model.Reservation{}).Where("status IN ('confirmed','cancelled','expired') AND created_at < ?", cutoff).
				Where("NOT EXISTS (?)", unsettled("reservation_id", "reservations.id")),
			table: &model.Reservation{}, children: []child{{&model.ReservationMatch{}, "reservation_id"}, {&model.ProtocolSettlement{}, "reservation_id"}},
		},
		{
			old: db.Model(&model.Trade{}).Where("executed_at < ?", cutoff).
				Where("NOT EXISTS (?)", unused(&model.BankOrderFill{}, "trade_id", "trades.id")),
			table: &model.Trade{},
		},
		{
			old: db.Model(&model.OrderBookEntry{}).Where("status NOT IN ('active','reserved') AND created_at < ?", cutoff).
				Where("NOT EXISTS (?)", unused(&model.Trade{}, "buy_entry_id", "order_book_entries.id")).
				Where("NOT EXISTS (?)", unused(&model.Trade{}, "sell_entry_id", "order_book_entries.id")).
				Where("NOT EXISTS (?)", unused(&model.ReservationMatch{}, "order_book_entry_id", "order_book_entries.id")).
				Where("NOT EXISTS (?)", unused(&model.BankOrder{}, "id", "order_book_entries.bank_order_id")),
			table: &model.OrderBookEntry{},
		},
		{
			old: db.Model(&model.ExternalOrder{}).Where("status = ? AND updated_at < ?", model.ExternalOrderClosed, cutoff).
				Where("NOT EXISTS (?)", unused(&model.ExternalTrade{}, "order_id", "external_orders.id").Where("updated_at >= ?", cutoff)),
			table: &model.ExternalOrder{}, children: []child{{&model.ExternalTrade{}, "order_id"}},
		},
		{
			old: db.Model(&model.ExternalTrade{}).Where("reservation_id IS NOT NULL AND status IN ? AND updated_at < ?",
				[]string{model.ExternalTradeSettled, model.ExternalTradeFailed}, cutoff),
			table: &model.ExternalTrade{},
		},
	})
}

// DeleteUnfilled deletes the orders of agents that were cancelled before they
// traded at all, if they are older than the cutoff.
func (s *RetentionService) DeleteUnfilled(ctx context.Context, cutoff time.Time) (int64, error) {
	db := s.db.WithContext(ctx)
	return s.delete(db, []step{{
		old: db.Model(&model.OrderBookEntry{}).
			Where("agent_id IS NOT NULL AND status = 'cancelled' AND remaining_quantity = quantity AND created_at < ?", cutoff.UTC()).
			Where("NOT EXISTS (?)", db.Model(&model.Trade{}).Select("1").Where("buy_entry_id = order_book_entries.id")).
			Where("NOT EXISTS (?)", db.Model(&model.Trade{}).Select("1").Where("sell_entry_id = order_book_entries.id")).
			Where("NOT EXISTS (?)", db.Model(&model.ReservationMatch{}).Select("1").Where("order_book_entry_id = order_book_entries.id")),
		table: &model.OrderBookEntry{},
	}})
}

// DeleteAgentTrades deletes the trades in which no bank took part, and then the
// finished orders of agents to which nothing refers.
func (s *RetentionService) DeleteAgentTrades(ctx context.Context, cutoff time.Time) (int64, error) {
	cutoff = cutoff.UTC()
	db := s.db.WithContext(ctx)
	exists := func(table any, condition string) *gorm.DB { return db.Model(table).Select("1").Where(condition) }
	return s.delete(db, []step{
		{
			// A trade of a reservation names the agent's order on both sides.
			old: db.Model(&model.Trade{}).
				Where("executed_at < ? AND buy_entry_id <> sell_entry_id AND settlement_group = 0 AND reversal_of IS NULL", cutoff).
				Where("NOT EXISTS (?)", exists(&model.BankOrderFill{}, "trade_id = trades.id")).
				Where("NOT EXISTS (?)", exists(&model.OrderBookEntry{}, "id IN (trades.buy_entry_id, trades.sell_entry_id) AND agent_id IS NULL")),
			table: &model.Trade{},
		},
		{
			old: db.Model(&model.OrderBookEntry{}).
				Where("agent_id IS NOT NULL AND status NOT IN ('active','reserved') AND created_at < ?", cutoff).
				Where("NOT EXISTS (?)", exists(&model.Trade{}, "buy_entry_id = order_book_entries.id")).
				Where("NOT EXISTS (?)", exists(&model.Trade{}, "sell_entry_id = order_book_entries.id")).
				Where("NOT EXISTS (?)", exists(&model.ReservationMatch{}, "order_book_entry_id = order_book_entries.id")),
			table: &model.OrderBookEntry{},
		},
	})
}

// step deletes the rows of a table that a query selects, after their children.
type step struct {
	old      *gorm.DB
	table    any
	children []child
}

func (s *RetentionService) delete(db *gorm.DB, steps []step) (int64, error) {
	var total int64
	for _, step := range steps {
		for {
			var ids []uint64
			if err := step.old.Session(&gorm.Session{}).Order("id").Limit(deleteBatch).Pluck("id", &ids).Error; err != nil {
				return total, err
			}
			if len(ids) == 0 {
				break
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				for _, c := range step.children {
					if err := tx.Where(c.column+" IN ?", ids).Delete(c.table).Error; err != nil {
						return err
					}
				}
				return tx.Where("id IN ?", ids).Delete(step.table).Error
			}); err != nil {
				return total, err
			}
			total += int64(len(ids))
		}
	}
	return total, nil
}
