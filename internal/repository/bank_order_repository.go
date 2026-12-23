package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type BankOrderRepository struct {
	db *gorm.DB
}

func NewBankOrderRepository(db *gorm.DB) *BankOrderRepository {
	return &BankOrderRepository{db: db}
}

func (r *BankOrderRepository) GetByID(id uint64) (*model.BankOrder, error) {
	var order model.BankOrder
	err := r.db.First(&order, id).Error
	return &order, err
}

// GetByReference returns the order for which a bank chose this reference.
func (r *BankOrderRepository) GetByReference(bankID uint64, reference string) (*model.BankOrder, error) {
	var order model.BankOrder
	err := r.db.Where("bank_id = ? AND client_reference = ?", bankID, reference).First(&order).Error
	return &order, err
}

// BankOrderFilters limits a list of orders. Empty values mean no limit.
type BankOrderFilters struct {
	Status          string
	ClientReference string
}

// List returns a page of a bank's orders on an exchange, newest first, and how
// many there are.
func (r *BankOrderRepository) List(bankID, exchangeID uint64, filters BankOrderFilters, page, perPage int) ([]model.BankOrder, int64, error) {
	q := r.db.Model(&model.BankOrder{}).
		Where("bank_id = ? AND listing_id IN (?)", bankID, r.db.Model(&model.Listing{}).Select("id").Where("exchange_id = ?", exchangeID))
	if filters.Status != "" {
		q = q.Where("status = ?", filters.Status)
	}
	if filters.ClientReference != "" {
		q = q.Where("client_reference = ?", filters.ClientReference)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var orders []model.BankOrder
	err := q.Order("id DESC").Offset((page - 1) * perPage).Limit(perPage).Find(&orders).Error
	return orders, total, err
}

// Fills returns the fills of orders by the ID of the order, oldest first.
func (r *BankOrderRepository) Fills(orderIDs []uint64) (map[uint64][]model.BankOrderFill, error) {
	var fills []model.BankOrderFill
	if err := r.db.Where("bank_order_id IN ?", orderIDs).Order("id").Find(&fills).Error; err != nil {
		return nil, err
	}
	byOrder := make(map[uint64][]model.BankOrderFill)
	for _, f := range fills {
		byOrder[f.BankOrderID] = append(byOrder[f.BankOrderID], f)
	}
	return byOrder, nil
}
