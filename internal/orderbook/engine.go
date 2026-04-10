package orderbook

import (
	"fmt"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// Engine is the core order book matching engine. It provides a single SubmitOrder
// code path used by BOTH simulated agents and banks -- no privilege distinction.
// Concurrency safety is achieved through per-listing mutexes and DB-level
// SELECT FOR UPDATE within transactions.
type Engine struct {
	db          *gorm.DB
	obRepo      *repository.OrderBookRepository
	tradeRepo   *repository.TradeRepository
	listingRepo *repository.ListingRepository
	agentRepo   *repository.AgentRepository
	locks       sync.Map // map[uint64]*sync.Mutex — per-listing locks
}

// NewEngine creates a new matching engine.
func NewEngine(db *gorm.DB, obRepo *repository.OrderBookRepository, tradeRepo *repository.TradeRepository, listingRepo *repository.ListingRepository, agentRepo *repository.AgentRepository) *Engine {
	return &Engine{db: db, obRepo: obRepo, tradeRepo: tradeRepo, listingRepo: listingRepo, agentRepo: agentRepo}
}

// getLock returns (or creates) a per-listing mutex so that only one match
// operation runs per listing at a time.
func (e *Engine) getLock(listingID uint64) *sync.Mutex {
	val, _ := e.locks.LoadOrStore(listingID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

// GetLock returns the per-listing mutex for external callers (e.g., MarketService).
func (e *Engine) GetLock(listingID uint64) *sync.Mutex {
	return e.getLock(listingID)
}

func (e *Engine) validateAndLockAgentBuy(tx *gorm.DB, agentID uint64, price decimal.Decimal, qty int64) error {
	agent, err := e.agentRepo.GetAgentForUpdate(tx, agentID)
	if err != nil {
		return fmt.Errorf("load agent: %w", err)
	}
	requiredCash := price.Mul(decimal.NewFromInt(qty))
	if agent.AvailableCash().LessThan(requiredCash) {
		return fmt.Errorf("insufficient cash: need %s, available %s", requiredCash, agent.AvailableCash())
	}
	return e.agentRepo.LockCash(tx, agentID, requiredCash)
}

func (e *Engine) validateAndLockAgentSell(tx *gorm.DB, agentID uint64, listingID uint64, qty int64) error {
	holding, err := e.agentRepo.GetHoldingForUpdate(tx, agentID, listingID)
	if err != nil {
		return fmt.Errorf("no holding for listing %d: %w", listingID, err)
	}
	if holding.AvailableQuantity() < qty {
		return fmt.Errorf("insufficient holdings: need %d, available %d", qty, holding.AvailableQuantity())
	}
	return e.agentRepo.LockHolding(tx, agentID, listingID, qty)
}

func (e *Engine) settleAgentBuyFill(tx *gorm.DB, agentID uint64, listingID uint64, fillPrice decimal.Decimal, fillQty int64, isMarketOrder bool, orderPrice *decimal.Decimal) error {
	fillCost := fillPrice.Mul(decimal.NewFromInt(fillQty))
	if isMarketOrder {
		return e.agentRepo.UpdateCashAndLock(tx, agentID, fillCost.Neg(), decimal.Zero)
	}
	lockedAmount := orderPrice.Mul(decimal.NewFromInt(fillQty))
	return e.agentRepo.UpdateCashAndLock(tx, agentID, fillCost.Neg(), lockedAmount.Neg())
}

func (e *Engine) settleAgentSellFill(tx *gorm.DB, agentID uint64, listingID uint64, fillPrice decimal.Decimal, fillQty int64, isMarketOrder bool) error {
	fillRevenue := fillPrice.Mul(decimal.NewFromInt(fillQty))
	if err := e.agentRepo.UpdateCashAndLock(tx, agentID, fillRevenue, decimal.Zero); err != nil {
		return err
	}
	lockDelta := int64(0)
	if !isMarketOrder {
		lockDelta = -fillQty
	}
	return e.agentRepo.UpdateHoldingQtyAndLock(tx, agentID, listingID, -fillQty, lockDelta)
}

func (e *Engine) upsertAgentHoldingInTx(tx *gorm.DB, agentID, listingID uint64, qty int64, price decimal.Decimal) error {
	var existing model.SimAgentHolding
	err := tx.Where("agent_id = ? AND listing_id = ?", agentID, listingID).First(&existing).Error
	if err != nil {
		return tx.Create(&model.SimAgentHolding{
			AgentID: agentID, ListingID: listingID, Quantity: qty, AvgBuyPrice: price,
		}).Error
	}
	totalCost := existing.AvgBuyPrice.Mul(decimal.NewFromInt(existing.Quantity)).Add(price.Mul(decimal.NewFromInt(qty)))
	newQty := existing.Quantity + qty
	newAvg := totalCost.Div(decimal.NewFromInt(newQty))
	return tx.Model(&existing).Updates(map[string]interface{}{"quantity": newQty, "avg_buy_price": newAvg}).Error
}

// SubmitOrder inserts an order into the book and immediately attempts to match
// it against opposing resting orders using price-time priority.
//
// Returns the (possibly updated) entry, any trades that were executed, and an error.
// Both agent orders (AgentID set) and bank orders (BankOrderID set) use this
// identical code path.
func (e *Engine) SubmitOrder(entry *model.OrderBookEntry) (*model.OrderBookEntry, []model.Trade, error) {
	mu := e.getLock(entry.ListingID)
	mu.Lock()
	defer mu.Unlock()

	var trades []model.Trade
	err := e.db.Transaction(func(tx *gorm.DB) error {
		isAgentOrder := entry.AgentID != nil
		isMarketOrder := entry.OrderType == "market"
		isStopOrder := entry.OrderType == "stop" || entry.OrderType == "stop_limit"

		// Agent pre-validation and locking (limit/stop-limit only)
		if isAgentOrder && !isMarketOrder && !isStopOrder {
			if entry.Direction == "bid" {
				if entry.Price == nil {
					return fmt.Errorf("limit buy order requires a price")
				}
				if err := e.validateAndLockAgentBuy(tx, *entry.AgentID, *entry.Price, entry.Quantity); err != nil {
					return err
				}
			} else {
				if err := e.validateAndLockAgentSell(tx, *entry.AgentID, entry.ListingID, entry.Quantity); err != nil {
					return err
				}
			}
		}

		// Market orders: validate solvency upfront but don't lock
		if isAgentOrder && isMarketOrder {
			if entry.Direction == "bid" {
				agent, err := e.agentRepo.GetAgentForUpdate(tx, *entry.AgentID)
				if err != nil {
					return fmt.Errorf("load agent: %w", err)
				}
				if agent.AvailableCash().IsZero() || agent.AvailableCash().IsNegative() {
					return fmt.Errorf("no available cash for market buy")
				}
			} else {
				holding, err := e.agentRepo.GetHoldingForUpdate(tx, *entry.AgentID, entry.ListingID)
				if err != nil {
					return fmt.Errorf("no holding for market sell: %w", err)
				}
				if holding.AvailableQuantity() <= 0 {
					return fmt.Errorf("no available holdings for market sell")
				}
			}
		}

		// 1. Save the incoming order
		if err := tx.Create(entry).Error; err != nil {
			return err
		}

		// 2. Stop/stop_limit orders just sit on the book until triggered
		if entry.OrderType == "stop" || entry.OrderType == "stop_limit" {
			return nil
		}

		// 3. Find opposing matchable entries with SELECT FOR UPDATE
		var opposites []model.OrderBookEntry
		if entry.Direction == "bid" {
			// Buy: match against asks where ask.price <= our price (or market order matches all)
			if entry.OrderType == "market" || entry.Price == nil {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", entry.ListingID).
					Order("price ASC, created_at ASC").
					Find(&opposites)
			} else {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'ask' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL AND price <= ?", entry.ListingID, *entry.Price).
					Order("price ASC, created_at ASC").
					Find(&opposites)
			}
		} else { // ask
			// Sell: match against bids where bid.price >= our price (or market order matches all)
			if entry.OrderType == "market" || entry.Price == nil {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL", entry.ListingID).
					Order("price DESC, created_at ASC").
					Find(&opposites)
			} else {
				tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("listing_id = ? AND direction = 'bid' AND status = 'active' AND order_type IN ('limit','market') AND price IS NOT NULL AND price >= ?", entry.ListingID, *entry.Price).
					Order("price DESC, created_at ASC").
					Find(&opposites)
			}
		}

		// 4. All-or-none check: if we can't fill the full quantity, leave it resting
		if entry.AllOrNone {
			totalAvailable := int64(0)
			for _, o := range opposites {
				totalAvailable += o.RemainingQuantity
			}
			if totalAvailable < entry.RemainingQuantity {
				return nil // can't fill fully, rests on book
			}
		}

		// 5. For market orders, track remaining resources
		var remainingCash decimal.Decimal
		var remainingHoldings int64
		if isAgentOrder && isMarketOrder {
			if entry.Direction == "bid" {
				agent, _ := e.agentRepo.GetAgentForUpdate(tx, *entry.AgentID)
				remainingCash = agent.AvailableCash()
			} else {
				holding, _ := e.agentRepo.GetHoldingForUpdate(tx, *entry.AgentID, entry.ListingID)
				remainingHoldings = holding.AvailableQuantity()
			}
		}

		// 6. Match loop — price-time priority
		for i := range opposites {
			if entry.RemainingQuantity <= 0 {
				break
			}
			opp := &opposites[i]

			// Skip if opposing is also all-or-none and we can't fill it fully
			if opp.AllOrNone && opp.RemainingQuantity > entry.RemainingQuantity {
				continue
			}

			matchQty := entry.RemainingQuantity
			if opp.RemainingQuantity < matchQty {
				matchQty = opp.RemainingQuantity
			}

			// Execution price = the RESTING order's price (price-time priority rule)
			execPrice := *opp.Price

			// Market order cash/holding validation per fill
			if isAgentOrder && isMarketOrder {
				if entry.Direction == "bid" {
					fillCost := execPrice.Mul(decimal.NewFromInt(matchQty))
					if fillCost.GreaterThan(remainingCash) {
						if execPrice.IsPositive() {
							matchQty = remainingCash.Div(execPrice).IntPart()
						}
						if matchQty <= 0 {
							break
						}
					}
					remainingCash = remainingCash.Sub(execPrice.Mul(decimal.NewFromInt(matchQty)))
				} else {
					if matchQty > remainingHoldings {
						matchQty = remainingHoldings
					}
					if matchQty <= 0 {
						break
					}
					remainingHoldings -= matchQty
				}
			}

			trade := model.Trade{
				ListingID:  entry.ListingID,
				Price:      execPrice,
				Quantity:   matchQty,
				ExecutedAt: time.Now(),
			}
			if entry.Direction == "bid" {
				trade.BuyEntryID = entry.ID
				trade.SellEntryID = opp.ID
			} else {
				trade.BuyEntryID = opp.ID
				trade.SellEntryID = entry.ID
			}
			if err := tx.Create(&trade).Error; err != nil {
				return err
			}
			trades = append(trades, trade)

			// Update quantities
			entry.RemainingQuantity -= matchQty
			opp.RemainingQuantity -= matchQty

			if opp.RemainingQuantity <= 0 {
				opp.Status = "filled"
			}
			if err := tx.Save(opp).Error; err != nil {
				return err
			}

			// Settle incoming entry's agent
			if isAgentOrder {
				if entry.Direction == "bid" {
					if err := e.settleAgentBuyFill(tx, *entry.AgentID, entry.ListingID, execPrice, matchQty, isMarketOrder, entry.Price); err != nil {
						return err
					}
					if err := e.upsertAgentHoldingInTx(tx, *entry.AgentID, entry.ListingID, matchQty, execPrice); err != nil {
						return err
					}
				} else {
					if err := e.settleAgentSellFill(tx, *entry.AgentID, entry.ListingID, execPrice, matchQty, isMarketOrder); err != nil {
						return err
					}
				}
			}

			// Settle opposing entry's agent
			if opp.AgentID != nil {
				if opp.Direction == "ask" {
					if err := e.settleAgentSellFill(tx, *opp.AgentID, entry.ListingID, execPrice, matchQty, opp.OrderType == "market"); err != nil {
						return err
					}
				} else {
					if err := e.settleAgentBuyFill(tx, *opp.AgentID, entry.ListingID, execPrice, matchQty, opp.OrderType == "market", opp.Price); err != nil {
						return err
					}
					if err := e.upsertAgentHoldingInTx(tx, *opp.AgentID, entry.ListingID, matchQty, execPrice); err != nil {
						return err
					}
				}
			}
		}

		if entry.RemainingQuantity <= 0 {
			entry.Status = "filled"
		}
		return tx.Save(entry).Error
	})

	return entry, trades, err
}

// MarketPrice returns (bestBid + bestAsk) / 2 for a listing.
// If one side is empty, returns the other side's best price.
// If both empty, returns zero.
func (e *Engine) MarketPrice(listingID uint64) (decimal.Decimal, error) {
	bid, err := e.obRepo.BestBid(listingID)
	if err != nil {
		return decimal.Zero, err
	}
	ask, err := e.obRepo.BestAsk(listingID)
	if err != nil {
		return decimal.Zero, err
	}
	if bid == nil && ask == nil {
		return decimal.Zero, nil
	}
	if bid == nil {
		return *ask, nil
	}
	if ask == nil {
		return *bid, nil
	}
	return bid.Add(*ask).Div(decimal.NewFromInt(2)), nil
}

// UpdateListingPrice recalculates and updates a listing's price from the
// latest trade. Called after trades execute to keep listing data current.
func (e *Engine) UpdateListingPrice(listingID uint64, tradePrice decimal.Decimal, tradeVolume int64) error {
	listing, err := e.listingRepo.GetByID(listingID)
	if err != nil {
		return err
	}

	newPrice := tradePrice
	high := listing.High
	low := listing.Low
	if newPrice.GreaterThan(high) {
		high = newPrice
	}
	if low.IsZero() || newPrice.LessThan(low) {
		low = newPrice
	}
	change := newPrice.Sub(listing.Price)
	volume := listing.Volume + tradeVolume

	return e.listingRepo.UpdatePrice(listing, newPrice, high, low, change, volume)
}

// UnlockAgentOrder releases locked cash or holdings for a cancelled/expired order.
func (e *Engine) UnlockAgentOrder(tx *gorm.DB, entry *model.OrderBookEntry) error {
	if entry.AgentID == nil || entry.RemainingQuantity <= 0 {
		return nil
	}
	if entry.Direction == "bid" && entry.Price != nil {
		unlockAmount := entry.Price.Mul(decimal.NewFromInt(entry.RemainingQuantity))
		return e.agentRepo.UnlockCash(tx, *entry.AgentID, unlockAmount)
	} else if entry.Direction == "ask" {
		return e.agentRepo.UnlockHolding(tx, *entry.AgentID, entry.ListingID, entry.RemainingQuantity)
	}
	return nil
}
