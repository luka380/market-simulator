package repository_test

import (
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/testutil"
)

// storedBanks returns the banks table as text, whatever its columns are.
func storedBanks(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var rows []map[string]any
	if err := db.Table("banks").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(rows)
}

func TestOnlyTheHashOfAKeyIsStored(t *testing.T) {
	db := testutil.NewDB(t)
	bank := testutil.Bank(t, db, "one")
	if rows := storedBanks(t, db); strings.Contains(rows, bank.APIKey) || !strings.Contains(rows, model.HashAPIKey(bank.APIKey)) {
		t.Errorf("banks table must hold the hash and not the key: %s", rows)
	}
	repo := repository.NewBankRepository(db)
	got, err := repo.FindByAPIKey(bank.APIKey)
	if err != nil || got.ID != bank.ID {
		t.Errorf("found %+v, %v; want bank %d", got, err, bank.ID)
	}
	for name, key := range map[string]string{"unknown": "ms_wrong", "empty": "", "the stored hash": bank.APIKeyHash} {
		if _, err := repo.FindByAPIKey(key); err == nil {
			t.Errorf("%s key was accepted", name)
		}
	}
	if err := repo.Create(&model.Bank{Name: "no key"}); err == nil {
		t.Error("a bank without a key was stored")
	}
}
