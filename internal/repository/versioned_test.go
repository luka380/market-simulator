package repository_test

import (
	"errors"
	"testing"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/testutil"
)

func TestStaleListingUpdateIsRejected(t *testing.T) {
	db := testutil.NewDB(t)
	id := testutil.Listing(t, db, "TST", "100").ID
	repo := repository.NewListingRepository(db)
	first, _ := repo.GetByID(id)
	second, _ := repo.GetByID(id)

	p := testutil.Dec("110")
	if err := repo.UpdatePrice(first, p, p, p, p, 1); err != nil {
		t.Fatalf("first update: %v", err)
	}
	p = testutil.Dec("90")
	if err := repo.UpdatePrice(second, p, p, p, p, 1); !errors.Is(err, repository.ErrStaleRecord) {
		t.Fatalf("second update: err = %v, want ErrStaleRecord", err)
	}
	var stored model.Listing
	db.First(&stored, id)
	testutil.WantDecimal(t, "price", stored.Price, "110")
}
