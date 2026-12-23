package external

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
)

const (
	// longestWait is the longest pause between two looks at an open trade.
	longestWait = time.Minute
	// giveUpAfter is when a trade is given up if its exchange does not answer.
	giveUpAfter = 24 * time.Hour
	// orderCheck is the pause between two looks at a waiting order.
	orderCheck = time.Minute
	// lastFills is how long after its end an order may miss fills that the
	// exchange has reported but not settled.
	lastFills = 10 * time.Minute
)

// errCannotAfford means that an agent does not have what it wants to spend.
var errCannotAfford = errors.New("the agent does not have enough")

// lock sets aside what an agent needs: the cash for a purchase or the units for
// a sale.
func (t *Trader) lock(tx *gorm.DB, agentID, exchangeID uint64, ticker, direction string, quantity int64, cash decimal.Decimal) error {
	if direction == "buy" {
		agent, err := t.agentRepo.GetAgentForUpdate(tx, agentID)
		if err != nil {
			return err
		}
		if agent.AvailableCash().LessThan(cash) {
			return errCannotAfford
		}
		return t.agentRepo.LockCash(tx, agentID, cash)
	}
	result := tx.Model(&model.ExternalHolding{}).
		Where("agent_id = ? AND exchange_id = ? AND ticker = ? AND quantity - locked_quantity >= ?", agentID, exchangeID, ticker, quantity).
		Update("locked_quantity", gorm.Expr("locked_quantity + ?", quantity))
	if result.Error == nil && result.RowsAffected == 0 {
		return errCannotAfford
	}
	return result.Error
}

// unlock releases what lock has set aside.
func (t *Trader) unlock(tx *gorm.DB, agentID, exchangeID uint64, ticker, direction string, quantity int64, cash decimal.Decimal) error {
	if direction == "buy" {
		return t.agentRepo.UnlockCash(tx, agentID, cash)
	}
	return tx.Model(&model.ExternalHolding{}).Where("agent_id = ? AND exchange_id = ? AND ticker = ?", agentID, exchangeID, ticker).
		Update("locked_quantity", gorm.Expr("locked_quantity - ?", quantity)).Error
}

// Advance moves on every trade and order that is due. Exchanges do not wait for
// each other.
func (t *Trader) Advance() error {
	now := time.Now().UTC()
	var trades []model.ExternalTrade
	if err := t.db.Select("id", "exchange_id").Where("next_try_at <= ? AND status NOT IN ?", now, ended).Order("id").Find(&trades).Error; err != nil {
		return err
	}
	var orders []model.ExternalOrder
	if err := t.db.Select("id", "exchange_id").Where("next_try_at <= ? AND status = ?", now, model.ExternalOrderOpen).Order("id").Find(&orders).Error; err != nil {
		return err
	}
	work := make(map[uint64][]func())
	for _, trade := range trades {
		work[trade.ExchangeID] = append(work[trade.ExchangeID], func() { t.advanceTrade(trade.ID) })
	}
	for _, order := range orders {
		work[order.ExchangeID] = append(work[order.ExchangeID], func() { t.advanceOrder(order.ID) })
	}
	var wg sync.WaitGroup
	for _, steps := range work {
		wg.Go(func() {
			for _, step := range steps {
				step()
			}
		})
	}
	wg.Wait()
	return t.disconnect()
}

var ended = []string{model.ExternalTradeSettled, model.ExternalTradeFailed}

// disconnect closes the connections to exchanges that were deactivated, once
// nothing is open there any more.
func (t *Trader) disconnect() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range slices.Collect(maps.Keys(t.connections)) {
		var used int64
		if err := t.db.Model(&model.ExternalExchange{}).Where("id = ? AND active = ?", id, true).
			Or("id = ? AND id IN (?)", id, t.db.Model(&model.ExternalTrade{}).Select("exchange_id").Where("status NOT IN ?", ended)).
			Or("id = ? AND id IN (?)", id, t.db.Model(&model.ExternalOrder{}).Select("exchange_id").Where("status = ?", model.ExternalOrderOpen)).
			Count(&used).Error; err != nil {
			return err
		}
		if used == 0 {
			t.connections[id].close()
			delete(t.connections, id)
		}
	}
	return nil
}

// alone runs step while no other goroutine works on the same trade or order.
func (t *Trader) alone(kind string, id uint64, step func() error) {
	name := fmt.Sprintf("%s %d", kind, id)
	value, _ := t.busy.LoadOrStore(name, new(sync.Mutex))
	mu := value.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if err := step(); err != nil {
		log.Printf("WARN: external %s: %v", name, err)
	}
}

// outcome is how the exchange sees a trade.
type outcome int

const (
	waiting outcome = iota // it has not begun
	running                // something has to change hands
	done                   // our part is done, the other side of the trade is open
	settled
	failed
)

// outcomeOf asks the exchange about a trade.
func outcomeOf(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) (outcome, error) {
	var state *protocol.SettlementState
	if trade.ReservationID != nil {
		answer, err := remote.GetReservation(*trade.ReservationID)
		if protocol.HasCode(err, "not_found") {
			return failed, nil
		}
		if err != nil {
			return waiting, err
		}
		switch answer.Reservation.Status {
		case "pending":
			return waiting, nil
		case "confirmed":
			return settled, nil
		case "cancelled", "expired":
			return failed, nil
		}
		state = answer.Settlement
	} else {
		answer, err := remote.PollOrder(*order.RemoteID)
		if protocol.HasCode(err, "not_found") {
			return failed, nil
		}
		if err != nil {
			return waiting, err
		}
		state = settlementIn(answer, trade)
		if state == nil && trade.Status == model.ExternalTradeDone {
			return settled, nil // an exchange that says nothing has accepted our part
		}
	}
	if state == nil {
		return running, nil
	}
	switch state.Status {
	case model.SettlementSettled:
		return settled, nil
	case model.SettlementFailed:
		return failed, nil
	case model.SettlementPaymentReceived, model.SettlementStockReceived:
		return done, nil
	}
	return running, nil
}

// settlementIn finds the fill that a trade belongs to.
func settlementIn(answer *protocol.OrderResponse, trade *model.ExternalTrade) *protocol.SettlementState {
	for i := range answer.Settlements {
		if s := &answer.Settlements[i]; trade.SettlementID != nil && s.SettlementID == *trade.SettlementID {
			return s
		}
	}
	return nil
}

// advanceTrade takes a trade as far as it goes now: it confirms, does the
// agent's part and finds out how it ended.
func (t *Trader) advanceTrade(id uint64) {
	t.alone("trade", id, func() error {
		var trade model.ExternalTrade
		if err := t.db.First(&trade, id).Error; err != nil || trade.Ended() {
			t.busy.Delete(fmt.Sprintf("trade %d", id))
			return err
		}
		var order *model.ExternalOrder
		if trade.OrderID != nil {
			order = new(model.ExternalOrder)
			if err := t.db.First(order, *trade.OrderID).Error; err != nil {
				return err
			}
		}
		ext, err := t.exchanges.GetByID(trade.ExchangeID)
		if err != nil {
			return err
		}
		problem := t.negotiate(t.connect(ext), &trade, order)
		if trade.Ended() {
			return nil
		}
		if time.Since(trade.CreatedAt) > giveUpAfter {
			return errors.Join(fmt.Errorf("given up, the exchange does not say how it ended: %w", problem), t.end(&trade, false))
		}
		wait := min(time.Second<<min(trade.Attempts+1, 6), longestWait)
		return errors.Join(problem, t.db.Model(&trade).
			Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "next_try_at": time.Now().UTC().Add(wait)}).Error)
	})
}

// negotiate does one round of talking to the exchange about a trade.
func (t *Trader) negotiate(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) error {
	if trade.Attempts > 0 { // an earlier answer may have been lost
		if err := t.compare(remote, trade, order); err != nil || trade.Ended() || trade.Status == model.ExternalTradeDone {
			return err
		}
	}

	if trade.Status == model.ExternalTradeReserved {
		err := remote.Confirm(*trade.ReservationID, t.callbackURL(trade.Token))
		if protocol.Refused(err) {
			return errors.Join(err, t.end(trade, false)) // compare has seen that it was not confirmed before
		}
		if err != nil {
			return err
		}
		if err := t.move(trade, model.ExternalTradeAgreed); err != nil {
			return err
		}
	}

	if trade.Direction == "buy" && !trade.Received {
		return nil // the stock comes first
	}
	problem := t.doPart(remote, trade, order)
	if trade.Ended() {
		return problem
	}
	if problem == nil {
		if err := t.move(trade, model.ExternalTradeDone); err != nil {
			return err
		}
	} else if !protocol.Refused(problem) {
		return problem
	}
	// If the exchange refused it, the reason shows here: the trade has failed, or
	// it had received our part before.
	if err := t.compare(remote, trade, order); err != nil {
		return err
	}
	if trade.Ended() {
		return nil
	}
	return problem
}

// compare asks the exchange about a trade and takes over how far it is.
func (t *Trader) compare(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) error {
	result, err := outcomeOf(remote, trade, order)
	switch {
	case err != nil:
		return err
	case result == settled:
		return t.settle(remote, trade, order)
	case result == failed:
		return t.end(trade, false)
	case result == done:
		return t.move(trade, model.ExternalTradeDone)
	case result == running && trade.Status == model.ExternalTradeReserved:
		return t.move(trade, model.ExternalTradeAgreed)
	}
	return nil
}

// move sets the status of a trade that has not ended.
func (t *Trader) move(trade *model.ExternalTrade, status string) error {
	if err := t.db.Model(&model.ExternalTrade{}).Where("id = ? AND status NOT IN ?", trade.ID, ended).Update("status", status).Error; err != nil {
		return err
	}
	return t.db.First(trade, trade.ID).Error // a message may have changed it
}

// doPart sends the money for a purchase or the stock for a sale.
func (t *Trader) doPart(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) error {
	ref := protocol.SettlementReference{ReservationID: trade.ReservationID, SettlementID: trade.SettlementID}
	if order != nil {
		ref.OrderID = order.RemoteID
	}
	if trade.Direction == "buy" {
		return remote.SendPayment(protocol.ReceivePaymentRequest{
			SettlementReference: ref, Amount: trade.TotalCost, Currency: protocol.Currency, Type: protocol.MessagePayment,
		})
	}
	if err := t.learnQuantity(remote, trade, order); err != nil {
		return err
	}
	return remote.DeliverStock(protocol.ReceiveStockRequest{
		SettlementReference: ref, Ticker: trade.Ticker, Quantity: trade.Quantity, Price: trade.Price, TotalCost: trade.TotalCost,
		Type: protocol.MessageDelivery,
	})
}

// learnQuantity finds out how many units a payment for a sell order is for. The
// message itself does not say it.
func (t *Trader) learnQuantity(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) error {
	if trade.Quantity > 0 {
		return nil
	}
	answer, err := remote.PollOrder(*order.RemoteID)
	if err != nil {
		return err
	}
	if state := settlementIn(answer, trade); state != nil {
		trade.Quantity, trade.Price = state.Quantity, state.Price
	} else if i := slices.IndexFunc(answer.Fills, func(f protocol.OrderFill) bool { return f.TotalCost.Equal(trade.TotalCost) }); i >= 0 {
		trade.Quantity, trade.Price = answer.Fills[i].Quantity, answer.Fills[i].Price
	}
	open, err := t.openUnits(t.db, order)
	if err != nil {
		return err
	}
	if trade.Quantity <= 0 || trade.Quantity > open || trade.Price.LessThan(order.Price) ||
		!trade.TotalCost.Equal(trade.Price.Mul(decimal.NewFromInt(trade.Quantity))) {
		return errors.Join(fmt.Errorf("payment of %s for %d units at %s does not fit the order", trade.TotalCost, trade.Quantity, trade.Price), t.end(trade, false))
	}
	return t.db.Model(trade).Updates(map[string]any{"quantity": trade.Quantity, "price": trade.Price}).Error
}

// openUnits returns how much of an order is neither settled nor being settled.
func (t *Trader) openUnits(tx *gorm.DB, order *model.ExternalOrder) (int64, error) {
	var pending int64
	err := tx.Model(&model.ExternalTrade{}).Where("order_id = ? AND status NOT IN ?", order.ID, ended).
		Select("COALESCE(SUM(quantity), 0)").Scan(&pending).Error
	return order.Quantity - order.Settled - pending, err
}

// settle books a trade that the exchange has completed.
func (t *Trader) settle(remote exchange, trade *model.ExternalTrade, order *model.ExternalOrder) error {
	if trade.Direction == "sell" {
		if err := t.learnQuantity(remote, trade, order); err != nil {
			return err
		}
	}
	return t.end(trade, true)
}

// end gives a trade its final status, once, and books the result. An order keeps
// its lock for what was not settled.
func (t *Trader) end(trade *model.ExternalTrade, success bool) error {
	status := model.ExternalTradeFailed
	if success {
		status = model.ExternalTradeSettled
	}
	err := t.db.Transaction(func(tx *gorm.DB) error {
		var current model.ExternalTrade
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, trade.ID).Error; err != nil || current.Ended() {
			status = current.Status
			return err
		}
		if err := tx.Model(&current).Update("status", status).Error; err != nil {
			return err
		}
		locked := trade.TotalCost
		if trade.OrderID != nil {
			if !success {
				return nil
			}
			var order model.ExternalOrder
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, *trade.OrderID).Error; err != nil {
				return err
			}
			locked = order.Price.Mul(decimal.NewFromInt(trade.Quantity))
			if err := tx.Model(&order).Update("settled", gorm.Expr("settled + ?", trade.Quantity)).Error; err != nil {
				return err
			}
		}
		if err := t.unlock(tx, trade.AgentID, trade.ExchangeID, trade.Ticker, trade.Direction, trade.Quantity, locked); err != nil || !success {
			return err
		}
		return t.book(tx, trade)
	})
	if err != nil {
		return err
	}
	trade.Status = status
	log.Printf("external trade %d: agent %d, %s %d %s for %s: %s", trade.ID, trade.AgentID, trade.Direction, trade.Quantity, trade.Ticker, trade.TotalCost, trade.Status)
	if trade.OrderID != nil {
		// The order may have ended with it.
		return t.db.Model(&model.ExternalOrder{}).Where("id = ?", *trade.OrderID).Update("next_try_at", time.Now().UTC()).Error
	}
	return nil
}

// book exchanges cash for units, or the other way round. The cash leaves or
// enters the simulated market.
func (t *Trader) book(tx *gorm.DB, trade *model.ExternalTrade) error {
	cash, units := trade.TotalCost.Neg(), trade.Quantity
	if trade.Direction == "sell" {
		cash, units = cash.Neg(), -units
	}
	if err := t.agentRepo.UpdateCashAndLock(tx, trade.AgentID, cash, decimal.Zero); err != nil {
		return err
	}
	if err := repository.NewMarketTotalRepository(tx).AddCash(cash); err != nil {
		return err
	}
	var holding model.ExternalHolding
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("agent_id = ? AND exchange_id = ? AND ticker = ?", trade.AgentID, trade.ExchangeID, trade.Ticker).First(&holding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&model.ExternalHolding{
			AgentID: trade.AgentID, ExchangeID: trade.ExchangeID, Ticker: trade.Ticker, Quantity: units, AvgBuyPrice: trade.Price,
		}).Error
	}
	if err != nil {
		return err
	}
	changes := map[string]any{"quantity": gorm.Expr("quantity + ?", units)}
	if units > 0 {
		paid := holding.AvgBuyPrice.Mul(decimal.NewFromInt(holding.Quantity)).Add(trade.TotalCost)
		changes["avg_buy_price"] = paid.DivRound(decimal.NewFromInt(holding.Quantity+units), 8)
	}
	return tx.Model(&holding).Updates(changes).Error
}

// advanceOrder looks at a waiting order. It cancels the order when its time is
// over and releases the rest of its lock when nothing more can come of it.
func (t *Trader) advanceOrder(id uint64) {
	t.alone("order", id, func() error {
		var order model.ExternalOrder
		if err := t.db.First(&order, id).Error; err != nil || order.Status != model.ExternalOrderOpen {
			t.busy.Delete(fmt.Sprintf("order %d", id))
			return err
		}
		if err := t.db.Model(&order).Update("next_try_at", time.Now().UTC().Add(orderCheck)).Error; err != nil {
			return err
		}
		ext, err := t.exchanges.GetByID(order.ExchangeID)
		if err != nil {
			return err
		}
		remote := t.connect(ext)
		if order.RemoteID == nil {
			if time.Since(order.CreatedAt) < orderCheck {
				return nil
			}
			// The answer was lost. An exchange that refuses to search knows no
			// references; then only a fill could tell us that the order exists.
			found, err := remote.FindOrder(order.Token)
			if err != nil && !protocol.Refused(err) {
				return err
			}
			if found == nil {
				return t.closeOrder(id) // the exchange has never heard of it
			}
			if err := t.db.Model(&order).Update("remote_id", found.OrderID).Error; err != nil {
				return err
			}
			order.RemoteID = &found.OrderID
		}
		over := !time.Now().Before(order.ExpiresAt)
		if over {
			// It is refused if the order has ended, which the next answer shows.
			if err := remote.CancelOrder(*order.RemoteID); err != nil && !protocol.Refused(err) {
				return err
			}
		}
		answer, err := remote.PollOrder(*order.RemoteID)
		if protocol.HasCode(err, "not_found") {
			return t.closeOrder(id)
		}
		if err != nil {
			return err
		}
		if answer.Status != "filled" && answer.Status != "cancelled" {
			return nil
		}
		if order.Settled < answer.FilledQuantity && time.Since(order.ExpiresAt) < lastFills {
			return nil // a fill is still to be settled
		}
		return t.closeOrder(id)
	})
}

// closeOrder releases what an order has locked, unless a fill of it is being
// settled.
func (t *Trader) closeOrder(id uint64) error {
	return t.db.Transaction(func(tx *gorm.DB) error {
		var order model.ExternalOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, id).Error; err != nil || order.Status != model.ExternalOrderOpen {
			return err
		}
		var open int64
		if err := tx.Model(&model.ExternalTrade{}).Where("order_id = ? AND status NOT IN ?", id, ended).Count(&open).Error; err != nil || open > 0 {
			return err
		}
		if err := tx.Model(&order).Update("status", model.ExternalOrderClosed).Error; err != nil {
			return err
		}
		left := order.Quantity - order.Settled
		return t.unlock(tx, order.AgentID, order.ExchangeID, order.Ticker, order.Direction, left, order.Price.Mul(decimal.NewFromInt(left)))
	})
}
