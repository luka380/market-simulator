package repository

import (
	"errors"

	"gorm.io/gorm"
)

// ErrStaleRecord means the row changed after it was read (optimistic locking).
var ErrStaleRecord = errors.New("record was modified concurrently")

// SaveVersioned updates a model that carries a Version column and reports
// ErrStaleRecord when the version no longer matches.
//
// A plain Save cannot be used for this: when the versioned UPDATE matches no
// row, GORM falls back to INSERT ... ON CONFLICT DO UPDATE and overwrites the
// newer row. Selecting the columns explicitly turns that fallback off.
func SaveVersioned(db *gorm.DB, value any) error {
	result := db.Select("*").Save(value)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrStaleRecord
	}
	return nil
}
