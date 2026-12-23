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

func (r *ReservationRepository) GetByID(id uint64) (*model.Reservation, error) {
	var res model.Reservation
	err := r.db.First(&res, id).Error
	return &res, err
}

func (r *ReservationRepository) GetMatchesByReservation(resID uint64) ([]model.ReservationMatch, error) {
	var matches []model.ReservationMatch
	err := r.db.Where("reservation_id = ?", resID).Find(&matches).Error
	return matches, err
}

// FindExpired returns the reservations in the given state whose time is over.
func (r *ReservationRepository) FindExpired(status string) ([]model.Reservation, error) {
	var reservations []model.Reservation
	err := r.db.Where("status = ? AND expires_at < ?", status, time.Now()).Find(&reservations).Error
	return reservations, err
}
