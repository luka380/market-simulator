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

func (r *BankOrderRepository) Create(order *model.BankOrder) error {
	return r.db.Create(order).Error
}

func (r *BankOrderRepository) GetByID(id uint64) (*model.BankOrder, error) {
	var order model.BankOrder
	err := r.db.First(&order, id).Error
	return &order, err
}

func (r *BankOrderRepository) GetByIDWithFills(id uint64) (*model.BankOrder, []model.BankOrderFill, error) {
	var order model.BankOrder
	if err := r.db.First(&order, id).Error; err != nil {
		return nil, nil, err
	}
	var fills []model.BankOrderFill
	if err := r.db.Where("bank_order_id = ?", id).Order("id").Find(&fills).Error; err != nil {
		return &order, nil, err
	}
	return &order, fills, nil
}

func (r *BankOrderRepository) Update(order *model.BankOrder) error {
	return SaveVersioned(r.db, order)
}
