package orderbook

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// A bank can ask for the fills of its order to be settled: stock and money change
// hands over the protocol. The trade is made at once, as for every order, but it
// stands only when the settlements of its two sides have succeeded. Until then
// agents cannot use what they received. If a settlement fails, the trade is
// undone by a second one in the other direction.

// OnSettlement registers who carries out settlements and how long each may take.
// Without it, no fill is settled. Call it before trading starts.
func (e *Engine) OnSettlement(timeout time.Duration, listener func([]model.ProtocolSettlement)) {
	e.settlementTimeout, e.onSettlement = timeout, listener
}

// PublishSettlements hands over new settlements after they are committed.
func (e *Engine) PublishSettlements(settlements []model.ProtocolSettlement) {
	if len(settlements) > 0 {
		e.onSettlement(settlements)
	}
}

// Settles reports whether the fills of an order have to be settled.
func (e *Engine) Settles(entry *model.OrderBookEntry) bool {
	return entry.Settles && e.onSettlement != nil
}

// Leg is a trade that has to be settled, with the orders that took part in it.
type Leg struct {
	Trade   model.Trade
	Entries []*model.OrderBookEntry
}

// OpenSettlements creates a settlement for every order in the legs that needs
// one. Together with the trades they join the given group, or a new one if it is
// zero. All legs belong to one listing.
func (e *Engine) OpenSettlements(tx *gorm.DB, group uint64, legs []Leg) ([]model.ProtocolSettlement, error) {
	var listing model.Listing
	if err := tx.First(&listing, legs[0].Trade.ListingID).Error; err != nil {
		return nil, err
	}
	ticker := repository.NewListingRepository(tx).Ticker(&listing)
	deadline := time.Now().UTC().Add(e.settlementTimeout)
	var opened []model.ProtocolSettlement
	var trades []uint64
	for _, leg := range legs {
		trades = append(trades, leg.Trade.ID)
		for _, entry := range leg.Entries {
			if !e.Settles(entry) {
				continue
			}
			var order model.BankOrder
			if err := tx.First(&order, *entry.BankOrderID).Error; err != nil {
				return nil, fmt.Errorf("load bank order: %w", err)
			}
			settlement := model.ProtocolSettlement{
				BankID: order.BankID, ListingID: listing.ID, OrderID: &order.ID, GroupID: group, Deadline: &deadline,
				Direction: order.Direction, Ticker: ticker, Quantity: leg.Trade.Quantity, Price: leg.Trade.Price, TotalCost: value(&leg.Trade),
				CounterpartyURL: order.CallbackURL, Status: model.SettlementConfirming,
			}
			if err := tx.Create(&settlement).Error; err != nil {
				return nil, err
			}
			if group == 0 {
				group = settlement.ID
				settlement.GroupID = group
				if err := tx.Model(&settlement).UpdateColumn("group_id", group).Error; err != nil {
					return nil, err
				}
			}
			opened = append(opened, settlement)
		}
	}
	return opened, tx.Model(&model.Trade{}).Where("id IN ?", trades).UpdateColumn("settlement_group", group).Error
}

// side is one order's part in a trade. A trade with a client's reservation has
// only one, because the client has no order in the book.
type side struct {
	trade       *model.Trade
	entry       *model.OrderBookEntry
	withClient  bool // the counterparty is not an agent
	isAgent     bool
	isBankOrder bool
}

// sides loads the orders behind the trades of a settlement group.
func sides(tx *gorm.DB, group uint64) ([]model.Trade, []side, error) {
	var trades []model.Trade
	if err := tx.Where("settlement_group = ? AND reversal_of IS NULL", group).Order("id").Find(&trades).Error; err != nil {
		return nil, nil, err
	}
	var result []side
	for i := range trades {
		t := &trades[i]
		var entries []model.OrderBookEntry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", []uint64{t.BuyEntryID, t.SellEntryID}).
			Order("id").Find(&entries).Error; err != nil {
			return nil, nil, err
		}
		for j := range entries {
			other := &entries[len(entries)-1-j]
			result = append(result, side{
				trade: t, entry: &entries[j], withClient: len(entries) == 1 || other.AgentID == nil,
				isAgent: entries[j].AgentID != nil, isBankOrder: entries[j].BankOrderID != nil,
			})
		}
	}
	return trades, result, nil
}

// ReleaseGroup makes the trades of a settlement group final: agents may use what
// they received.
func (e *Engine) ReleaseGroup(tx *gorm.DB, group uint64) error {
	_, parts, err := sides(tx, group)
	if err != nil {
		return err
	}
	for _, s := range parts {
		if !s.isAgent {
			continue
		}
		if s.entry.Direction == "ask" {
			err = e.agentRepo.UnlockCash(tx, *s.entry.AgentID, value(s.trade))
		} else {
			err = e.agentRepo.UnlockHolding(tx, *s.entry.AgentID, s.entry.ListingID, s.trade.Quantity)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ReverseGroup undoes the trades of a settlement group. Agents get back what
// they gave. The orders of banks lose the fills: those named in failed are
// cancelled, because their bank did not keep its part, the others wait in the
// book again. It returns the changed orders of banks and the entries that are back
// in the book, for Return.
func (e *Engine) ReverseGroup(tx *gorm.DB, group uint64, failed map[uint64]bool, book *BookChanges) (changed []model.BankOrder, returned []uint64, err error) {
	trades, parts, err := sides(tx, group)
	if err != nil {
		return nil, nil, err
	}
	undone := make(map[uint64]*model.Trade, len(trades))
	for i := range trades {
		t := &trades[i]
		reversal := &model.Trade{
			ListingID: t.ListingID, BuyEntryID: t.SellEntryID, SellEntryID: t.BuyEntryID, Price: t.Price, Quantity: t.Quantity,
			ExecutedAt: time.Now(), SettlementGroup: group, ReversalOf: &t.ID,
		}
		if err := tx.Create(reversal).Error; err != nil {
			return nil, nil, err
		}
		undone[t.ID] = reversal
	}

	if len(trades) > 0 {
		if err := e.undoOpenInterest(tx, trades); err != nil {
			return nil, nil, err
		}
	}

	orders := make(map[uint64]*model.BankOrder)
	var ids []uint64
	for _, s := range parts {
		switch {
		case s.isAgent:
			if err := e.undoAgentFill(tx, &s); err != nil {
				return nil, nil, err
			}
		case s.isBankOrder:
			id := *s.entry.BankOrderID
			if orders[id] == nil {
				orders[id] = &model.BankOrder{}
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(orders[id], id).Error; err != nil {
					return nil, nil, err
				}
				ids = append(ids, id)
			}
			entry, err := undoBankFill(tx, &s, orders[id], undone[s.trade.ID], failed[id], book)
			if err != nil {
				return nil, nil, err
			}
			if entry != 0 {
				returned = append(returned, entry)
			}
		}
	}
	for _, id := range ids {
		if failed[id] {
			if err := cancelWaiting(tx, id, book); err != nil {
				return nil, nil, err
			}
		}
		if err := repository.SaveVersioned(tx, orders[id]); err != nil {
			return nil, nil, err
		}
		changed = append(changed, *orders[id])
	}
	return changed, returned, nil
}

// undoOpenInterest takes the contracts of undone option trades back. All trades
// are in one listing.
func (e *Engine) undoOpenInterest(tx *gorm.DB, trades []model.Trade) error {
	var listing model.Listing
	if err := tx.First(&listing, trades[0].ListingID).Error; err != nil || listing.SecurityType != "option" {
		return err
	}
	var contracts int64
	for _, trade := range trades {
		contracts += trade.Quantity
	}
	return e.addOpenInterest(tx, listing.SecurityID, -contracts)
}

func (e *Engine) undoAgentFill(tx *gorm.DB, s *side) error {
	agent, cost, units := *s.entry.AgentID, value(s.trade), s.trade.Quantity
	other := "ask" // undoing a purchase takes the units out of the market again
	if s.entry.Direction == "ask" {
		other = "bid"
		if err := e.agentRepo.UpdateCashAndLock(tx, agent, cost.Neg(), cost.Neg()); err != nil {
			return err
		}
		if err := e.agentRepo.UpdateHoldingQtyAndLock(tx, agent, s.entry.ListingID, units, 0); err != nil {
			return err
		}
	} else {
		if err := e.agentRepo.UpdateHoldingQtyAndLock(tx, agent, s.entry.ListingID, -units, -units); err != nil {
			return err
		}
		if err := tx.Model(&model.SimAgent{}).Where("id = ?", agent).Update("cash_balance", gorm.Expr("cash_balance + ?", cost)).Error; err != nil {
			return err
		}
	}
	if !s.withClient {
		return nil
	}
	return recordExchangeWithOutside(tx, other, s.trade)
}

// undoBankFill takes a fill back from an order. The caller saves the order.
// It returns the entry that is back in the book, or zero.
func undoBankFill(tx *gorm.DB, s *side, order *model.BankOrder, reversal *model.Trade, failed bool, book *BookChanges) (uint64, error) {
	if err := tx.Create(&model.BankOrderFill{
		BankOrderID: order.ID, TradeID: reversal.ID, Price: reversal.Price, Quantity: -reversal.Quantity,
		TotalCost: value(reversal).Neg(), FilledAt: reversal.ExecutedAt,
	}).Error; err != nil {
		return 0, err
	}
	order.FilledQuantity -= s.trade.Quantity
	if failed || order.Status == "cancelled" {
		order.Status = "cancelled"
		return 0, nil
	}
	order.Status = "partial"
	if order.FilledQuantity == 0 {
		order.Status = "active"
	}
	// Read again: another trade of the group can have changed the entry.
	var entry model.OrderBookEntry
	if err := tx.First(&entry, s.entry.ID).Error; err != nil {
		return 0, err
	}
	if entry.Status == "reserved" {
		// The rest of it waits for another client, who counts on its quantity.
		// What comes back gets an entry of its own.
		entry = model.OrderBookEntry{
			ListingID: entry.ListingID, Direction: entry.Direction, OrderType: entry.OrderType, Price: entry.Price,
			Quantity: s.trade.Quantity, BankOrderID: entry.BankOrderID, Settles: entry.Settles,
		}
	}
	book.Before(&entry)
	entry.RemainingQuantity += s.trade.Quantity
	entry.Status = "active"
	if entry.ID == 0 {
		if err := tx.Create(&entry).Error; err != nil {
			return 0, err
		}
	} else if err := repository.SaveVersioned(tx, &entry); err != nil {
		return 0, err
	}
	book.After(&entry)
	return entry.ID, nil
}

// cancelWaiting takes what is left of an order out of the book. A part that is
// reserved stays, because another client counts on it.
func cancelWaiting(tx *gorm.DB, bankOrderID uint64, book *BookChanges) error {
	var entries []model.OrderBookEntry
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("bank_order_id = ? AND status = 'active'", bankOrderID).Find(&entries).Error; err != nil {
		return err
	}
	for i := range entries {
		book.Before(&entries[i])
		entries[i].Status = "cancelled"
		if err := repository.SaveVersioned(tx, &entries[i]); err != nil {
			return err
		}
	}
	return nil
}
