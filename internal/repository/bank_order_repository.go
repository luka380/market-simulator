package repository

import (
	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type BankOrderFilters struct {
	Status     string
	Direction  string
	ListingID  uint64
	ExchangeID uint64
}

type BankOrderRepository struct {
	db *gorm.DB
}

func NewBankOrderRepository(db *gorm.DB) *BankOrderRepository {
	return &BankOrderRepository{db: db}
}

func (r *BankOrderRepository) Create(order *model.BankOrder) error {
	return r.db.Create(order).Error
}

func (r *BankOrderRepository) CreateInTx(tx *gorm.DB, order *model.BankOrder) error {
	return tx.Create(order).Error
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
	if err := r.db.Where("bank_order_id = ?", id).Order("filled_at ASC").Find(&fills).Error; err != nil {
		return &order, nil, err
	}
	return &order, fills, nil
}

func (r *BankOrderRepository) ListByBank(bankID uint64, filters BankOrderFilters) ([]model.BankOrder, error) {
	var orders []model.BankOrder
	q := r.db.Where("bank_orders.bank_id = ?", bankID)
	if filters.Status != "" {
		q = q.Where("bank_orders.status = ?", filters.Status)
	}
	if filters.Direction != "" {
		q = q.Where("bank_orders.direction = ?", filters.Direction)
	}
	if filters.ListingID != 0 {
		q = q.Where("bank_orders.listing_id = ?", filters.ListingID)
	}
	if filters.ExchangeID != 0 {
		q = q.Joins("JOIN listings ON listings.id = bank_orders.listing_id").
			Where("listings.exchange_id = ?", filters.ExchangeID)
	}
	err := q.Order("bank_orders.created_at DESC").Find(&orders).Error
	return orders, err
}

func (r *BankOrderRepository) Update(order *model.BankOrder) error {
	result := r.db.Save(order)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *BankOrderRepository) CreateFill(fill *model.BankOrderFill) error {
	return r.db.Create(fill).Error
}

func (r *BankOrderRepository) CreateFillInTx(tx *gorm.DB, fill *model.BankOrderFill) error {
	return tx.Create(fill).Error
}

func (r *BankOrderRepository) GetFillsByOrder(orderID uint64) ([]model.BankOrderFill, error) {
	var fills []model.BankOrderFill
	err := r.db.Where("bank_order_id = ?", orderID).Order("filled_at ASC").Find(&fills).Error
	return fills, err
}
