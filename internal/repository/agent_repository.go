package repository

import (
	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AgentRepository struct {
	db *gorm.DB
}

func NewAgentRepository(db *gorm.DB) *AgentRepository {
	return &AgentRepository{db: db}
}

func (r *AgentRepository) Create(agent *model.SimAgent) error {
	return r.db.Create(agent).Error
}

func (r *AgentRepository) GetByID(id uint64) (*model.SimAgent, error) {
	var agent model.SimAgent
	err := r.db.First(&agent, id).Error
	return &agent, err
}

func (r *AgentRepository) ListAll() ([]model.SimAgent, error) {
	var agents []model.SimAgent
	err := r.db.Find(&agents).Error
	return agents, err
}

func (r *AgentRepository) ListByArchetype(archetype string) ([]model.SimAgent, error) {
	var agents []model.SimAgent
	err := r.db.Where("archetype = ?", archetype).Find(&agents).Error
	return agents, err
}

func (r *AgentRepository) UpdateCash(id uint64, newBalance decimal.Decimal) error {
	return r.db.Model(&model.SimAgent{}).Where("id = ?", id).Update("cash_balance", newBalance).Error
}

func (r *AgentRepository) Count() (int64, error) {
	var count int64
	err := r.db.Model(&model.SimAgent{}).Count(&count).Error
	return count, err
}

func (r *AgentRepository) UpsertHolding(h *model.SimAgentHolding) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "agent_id"}, {Name: "listing_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"quantity", "locked_quantity", "avg_buy_price"}),
	}).Create(h).Error
}

func (r *AgentRepository) GetHolding(agentID, listingID uint64) (*model.SimAgentHolding, error) {
	var holding model.SimAgentHolding
	err := r.db.Where("agent_id = ? AND listing_id = ?", agentID, listingID).First(&holding).Error
	return &holding, err
}

func (r *AgentRepository) ListHoldings(agentID uint64) ([]model.SimAgentHolding, error) {
	var holdings []model.SimAgentHolding
	err := r.db.Where("agent_id = ?", agentID).Find(&holdings).Error
	return holdings, err
}

func (r *AgentRepository) LockCash(tx *gorm.DB, agentID uint64, amount decimal.Decimal) error {
	return tx.Model(&model.SimAgent{}).Where("id = ?", agentID).Update("locked_cash", gorm.Expr("locked_cash + ?", amount)).Error
}

func (r *AgentRepository) UnlockCash(tx *gorm.DB, agentID uint64, amount decimal.Decimal) error {
	return tx.Model(&model.SimAgent{}).Where("id = ?", agentID).Update("locked_cash", gorm.Expr("locked_cash - ?", amount)).Error
}

func (r *AgentRepository) UpdateCashAndLock(tx *gorm.DB, agentID uint64, cashDelta, lockDelta decimal.Decimal) error {
	return tx.Model(&model.SimAgent{}).Where("id = ?", agentID).Updates(map[string]interface{}{
		"cash_balance": gorm.Expr("cash_balance + ?", cashDelta),
		"locked_cash":  gorm.Expr("locked_cash + ?", lockDelta),
	}).Error
}

func (r *AgentRepository) LockHolding(tx *gorm.DB, agentID, listingID uint64, qty int64) error {
	return tx.Model(&model.SimAgentHolding{}).Where("agent_id = ? AND listing_id = ?", agentID, listingID).Update("locked_quantity", gorm.Expr("locked_quantity + ?", qty)).Error
}

func (r *AgentRepository) UnlockHolding(tx *gorm.DB, agentID, listingID uint64, qty int64) error {
	return tx.Model(&model.SimAgentHolding{}).Where("agent_id = ? AND listing_id = ?", agentID, listingID).Update("locked_quantity", gorm.Expr("locked_quantity - ?", qty)).Error
}

func (r *AgentRepository) UpdateHoldingQtyAndLock(tx *gorm.DB, agentID, listingID uint64, qtyDelta, lockDelta int64) error {
	return tx.Model(&model.SimAgentHolding{}).Where("agent_id = ? AND listing_id = ?", agentID, listingID).Updates(map[string]interface{}{
		"quantity":        gorm.Expr("quantity + ?", qtyDelta),
		"locked_quantity": gorm.Expr("locked_quantity + ?", lockDelta),
	}).Error
}

func (r *AgentRepository) GetAgentForUpdate(tx *gorm.DB, agentID uint64) (*model.SimAgent, error) {
	var agent model.SimAgent
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&agent, agentID).Error
	return &agent, err
}

func (r *AgentRepository) GetHoldingForUpdate(tx *gorm.DB, agentID, listingID uint64) (*model.SimAgentHolding, error) {
	var holding model.SimAgentHolding
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("agent_id = ? AND listing_id = ?", agentID, listingID).First(&holding).Error
	return &holding, err
}
