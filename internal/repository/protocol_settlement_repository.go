package repository

import (
	"time"

	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type ProtocolSettlementRepository struct {
	db *gorm.DB
}

func NewProtocolSettlementRepository(db *gorm.DB) *ProtocolSettlementRepository {
	return &ProtocolSettlementRepository{db: db}
}

func (r *ProtocolSettlementRepository) Create(s *model.ProtocolSettlement) error {
	return r.db.Create(s).Error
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

// MarkDelivered records that the stock has been sent and payment is due. The
// client may have paid before the delivery call returned, and that later state
// must not be overwritten. It reports whether the state changed.
func (r *ProtocolSettlementRepository) MarkDelivered(id uint64) (bool, error) {
	result := r.db.Model(&model.ProtocolSettlement{}).Where("id = ? AND status = 'confirming'", id).Update("status", "stock_delivered")
	return result.RowsAffected == 1, result.Error
}

// CloseOpen gives the unfinished settlement of a reservation its final status.
// It reports whether there was one. A failed one gets a pending reversal in the
// same step, so there is exactly one for it and a crash cannot lose it.
func (r *ProtocolSettlementRepository) CloseOpen(reservationID uint64, status string) (bool, error) {
	changes := map[string]any{"status": status}
	if status == "settlement_failed" {
		changes["reversal_status"] = "pending"
		changes["next_reversal_at"] = time.Now().UTC()
	}
	result := r.db.Model(&model.ProtocolSettlement{}).
		Where("reservation_id = ? AND status IN ('confirming','stock_delivered')", reservationID).Updates(changes)
	return result.RowsAffected == 1, result.Error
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
func (r *ProtocolSettlementRepository) EndReversal(reservationID uint64, status string) (bool, error) {
	result := r.db.Model(&model.ProtocolSettlement{}).
		Where("reservation_id = ? AND reversal_status = 'pending'", reservationID).
		Updates(map[string]any{"reversal_status": status, "next_reversal_at": nil})
	return result.RowsAffected == 1, result.Error
}
