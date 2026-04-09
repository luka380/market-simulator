package repository

import (
	"time"

	"github.com/market-simulator/internal/model"
	"gorm.io/gorm"
)

type ReservationRepository struct {
	db *gorm.DB
}

func NewReservationRepository(db *gorm.DB) *ReservationRepository {
	return &ReservationRepository{db: db}
}

func (r *ReservationRepository) Create(res *model.Reservation) error {
	return r.db.Create(res).Error
}

func (r *ReservationRepository) CreateInTx(tx *gorm.DB, res *model.Reservation) error {
	return tx.Create(res).Error
}

func (r *ReservationRepository) GetByID(id uint64) (*model.Reservation, error) {
	var res model.Reservation
	err := r.db.First(&res, id).Error
	return &res, err
}

func (r *ReservationRepository) CreateMatch(match *model.ReservationMatch) error {
	return r.db.Create(match).Error
}

func (r *ReservationRepository) CreateMatchInTx(tx *gorm.DB, match *model.ReservationMatch) error {
	return tx.Create(match).Error
}

func (r *ReservationRepository) GetMatchesByReservation(resID uint64) ([]model.ReservationMatch, error) {
	var matches []model.ReservationMatch
	err := r.db.Where("reservation_id = ?", resID).Find(&matches).Error
	return matches, err
}

func (r *ReservationRepository) FindExpired() ([]model.Reservation, error) {
	var reservations []model.Reservation
	err := r.db.Where("status = 'pending' AND expires_at < ?", time.Now()).Find(&reservations).Error
	return reservations, err
}

func (r *ReservationRepository) UpdateStatus(res *model.Reservation, status string) error {
	res.Status = status
	return r.db.Save(res).Error
}
