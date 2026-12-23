package repository

import (
	"errors"
	"time"

	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

// ErrSettlementEnded means that a settlement was completed, has failed or has
// passed its deadline.
var ErrSettlementEnded = errors.New("the settlement has ended")

type ProtocolSettlementRepository struct {
	db *gorm.DB
}

func NewProtocolSettlementRepository(db *gorm.DB) *ProtocolSettlementRepository {
	return &ProtocolSettlementRepository{db: db}
}

func (r *ProtocolSettlementRepository) GetByID(id uint64) (*model.ProtocolSettlement, error) {
	var s model.ProtocolSettlement
	err := r.db.First(&s, id).Error
	return &s, err
}

func (r *ProtocolSettlementRepository) GetByReservationID(resID uint64) (*model.ProtocolSettlement, error) {
	var s model.ProtocolSettlement
	err := r.db.Where("reservation_id = ?", resID).First(&s).Error
	return &s, err
}

// open selects the settlements that have not ended.
const open = "status NOT IN ('" + model.SettlementSettled + "','" + model.SettlementFailed + "')"

// ByOrder returns the settlements for the fills of a bank's order, oldest first.
func (r *ProtocolSettlementRepository) ByOrder(bankID, orderID uint64) ([]model.ProtocolSettlement, error) {
	var settlements []model.ProtocolSettlement
	err := r.db.Where("bank_id = ? AND order_id = ?", bankID, orderID).Order("id").Find(&settlements).Error
	return settlements, err
}

// Advance moves a settlement from one of the given states to the next one. The
// client may have answered before the call to it returned, and that later state
// must not be overwritten. It reports whether the state changed.
func (r *ProtocolSettlementRepository) Advance(s *model.ProtocolSettlement, to string, from ...string) (bool, error) {
	result := r.db.Model(&model.ProtocolSettlement{}).Where("id = ? AND status IN ? AND done = ?", s.ID, from, false).Update("status", to)
	if result.Error != nil || result.RowsAffected == 0 {
		return false, result.Error
	}
	s.Status = to
	return true, nil
}

// MarkDone records that the client has done its part, in time and once. It
// returns ErrSettlementEnded if that is not possible any more.
func (r *ProtocolSettlementRepository) MarkDone(s *model.ProtocolSettlement) error {
	status := model.SettlementPaymentReceived
	if s.Direction == "sell" {
		status = model.SettlementStockReceived
	}
	result := r.db.Model(&model.ProtocolSettlement{}).
		Where("id = ? AND done = ? AND deadline > ? AND "+open, s.ID, false, time.Now().UTC()).
		Updates(map[string]any{"done": true, "status": status})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrSettlementEnded
	}
	s.Done, s.Status = true, status
	return nil
}

// Unfinished reports whether a client in the group still has to do its part.
func (r *ProtocolSettlementRepository) Unfinished(groupID uint64) (bool, error) {
	var count int64
	err := r.db.Model(&model.ProtocolSettlement{}).Where("group_id = ? AND done = ?", groupID, false).Count(&count).Error
	return count > 0, err
}

// UnfinishedOrders returns the orders whose banks are to blame when a group
// fails: the one of the given settlement and those that are overdue as well.
func (r *ProtocolSettlementRepository) UnfinishedOrders(groupID, failedID uint64) (map[uint64]bool, error) {
	var ids []uint64
	err := r.db.Model(&model.ProtocolSettlement{}).
		Where("group_id = ? AND done = ? AND order_id IS NOT NULL AND (id = ? OR deadline <= ?)", groupID, false, failedID, time.Now().UTC()).
		Pluck("order_id", &ids).Error
	orders := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		orders[id] = true
	}
	return orders, err
}

// EndGroup gives the open settlements of a group their final status and returns
// them. If there is none, another caller was faster and it returns
// ErrSettlementEnded. Failed ones get a pending reversal in the same step,
// so there is exactly one for each and a crash cannot lose it.
func (r *ProtocolSettlementRepository) EndGroup(groupID uint64, status string) ([]model.ProtocolSettlement, error) {
	changes := map[string]any{"status": status}
	if status == model.SettlementFailed {
		changes["reversal_status"] = "pending"
		changes["next_reversal_at"] = time.Now().UTC()
	}
	result := r.db.Model(&model.ProtocolSettlement{}).Where("group_id = ? AND "+open, groupID).Updates(changes)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrSettlementEnded
	}
	var ended []model.ProtocolSettlement
	err := r.db.Where("group_id = ? AND status = ?", groupID, status).Order("id").Find(&ended).Error
	return ended, err
}

// AnyOpen reports whether a trade or reservation in one of the listings is still
// being settled.
func (r *ProtocolSettlementRepository) AnyOpen(listingIDs []uint64) (bool, error) {
	var count int64
	err := r.db.Model(&model.ProtocolSettlement{}).Where("listing_id IN ? AND "+open, listingIDs).Count(&count).Error
	return count > 0, err
}

// Overdue returns the settlements whose client has not done its part in time.
func (r *ProtocolSettlementRepository) Overdue() ([]model.ProtocolSettlement, error) {
	var overdue []model.ProtocolSettlement
	err := r.db.Where("done = ? AND deadline <= ? AND "+open, false, time.Now().UTC()).Order("id").Find(&overdue).Error
	return overdue, err
}

// DueReversals returns the settlements whose reversal has to be sent now.
func (r *ProtocolSettlementRepository) DueReversals() ([]model.ProtocolSettlement, error) {
	var due []model.ProtocolSettlement
	err := r.db.Where("reversal_status = 'pending' AND next_reversal_at <= ?", time.Now().UTC()).
		Order("next_reversal_at").Limit(100).Find(&due).Error
	return due, err
}

// ClaimReversal takes the next attempt for a reversal that is due and schedules
// the one after it. Of several callers with the same settlement only one gets
// it, so two attempts can never run at the same time.
func (r *ProtocolSettlementRepository) ClaimReversal(s *model.ProtocolSettlement, wait time.Duration) (bool, error) {
	now := time.Now().UTC()
	result := r.db.Model(&model.ProtocolSettlement{}).
		Where("id = ? AND reversal_status = 'pending' AND reversal_attempts = ? AND next_reversal_at <= ?", s.ID, s.ReversalAttempts, now).
		Updates(map[string]any{"reversal_attempts": s.ReversalAttempts + 1, "next_reversal_at": now.Add(wait)})
	return result.RowsAffected == 1, result.Error
}

// EndReversal ends a pending reversal as accepted or abandoned.
func (r *ProtocolSettlementRepository) EndReversal(id uint64, status string) error {
	return r.db.Model(&model.ProtocolSettlement{}).Where("id = ? AND reversal_status = 'pending'", id).
		Updates(map[string]any{"reversal_status": status, "next_reversal_at": nil}).Error
}

// UpgradeSettlements completes settlements that were stored before they named
// their bank and deadline themselves. It is safe on every start.
func UpgradeSettlements(db *gorm.DB) error {
	return db.Exec(`UPDATE protocol_settlements SET
		bank_id = (SELECT bank_id FROM reservations WHERE reservations.id = reservation_id),
		listing_id = (SELECT listing_id FROM reservations WHERE reservations.id = reservation_id),
		deadline = (SELECT expires_at FROM reservations WHERE reservations.id = reservation_id),
		group_id = id
		WHERE bank_id = 0 AND EXISTS (SELECT 1 FROM reservations WHERE reservations.id = reservation_id)`).Error
}
