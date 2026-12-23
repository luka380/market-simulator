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

	first.Price = testutil.Dec("110")
	if err := repo.Save(first); err != nil {
		t.Fatalf("first update: %v", err)
	}
	second.Price = testutil.Dec("90")
	if err := repo.Save(second); !errors.Is(err, repository.ErrStaleRecord) {
		t.Fatalf("second update: err = %v, want ErrStaleRecord", err)
	}
	var stored model.Listing
	db.First(&stored, id)
	testutil.WantDecimal(t, "price", stored.Price, "110")
}
