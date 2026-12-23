package repository

import (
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
// It reports whether there was one.
func (r *ProtocolSettlementRepository) CloseOpen(reservationID uint64, status string) (bool, error) {
	result := r.db.Model(&model.ProtocolSettlement{}).
		Where("reservation_id = ? AND status IN ('confirming','stock_delivered')", reservationID).Update("status", status)
	return result.RowsAffected == 1, result.Error
}
