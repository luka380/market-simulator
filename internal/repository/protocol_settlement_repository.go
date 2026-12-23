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

func (r *ProtocolSettlementRepository) GetByOrderID(orderID uint64) (*model.ProtocolSettlement, error) {
	var s model.ProtocolSettlement
	err := r.db.Where("order_id = ?", orderID).First(&s).Error
	return &s, err
}

func (r *ProtocolSettlementRepository) UpdateStatus(id uint64, status string) error {
	return r.db.Model(&model.ProtocolSettlement{}).Where("id = ?", id).Update("status", status).Error
}

// Transition moves a settlement to a new status only if it is still in one of
// the given states. It reports whether it did.
func (r *ProtocolSettlementRepository) Transition(id uint64, from []string, to string) (bool, error) {
	result := r.db.Model(&model.ProtocolSettlement{}).Where("id = ? AND status IN ?", id, from).Update("status", to)
	return result.RowsAffected == 1, result.Error
}

func (r *ProtocolSettlementRepository) ListPending() ([]model.ProtocolSettlement, error) {
	var settlements []model.ProtocolSettlement
	err := r.db.Where("status IN ('pending','confirming','stock_delivered')").Find(&settlements).Error
	return settlements, err
}
