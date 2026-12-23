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

func TestPlainTextKeysOfOldDatabasesAreHashed(t *testing.T) {
	db := testutil.NewDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	// The table as earlier versions created it.
	exec("DROP TABLE bank_order_fills")
	exec("DROP TABLE bank_orders")
	exec("DROP TABLE reservation_matches")
	exec("DROP TABLE reservations")
	exec("DROP TABLE external_exchanges")
	exec("DROP TABLE banks")
	id := "integer PRIMARY KEY AUTOINCREMENT"
	if testutil.OnPostgres() {
		id = "bigserial PRIMARY KEY"
	}
	exec("CREATE TABLE banks (id " + id + ", name text NOT NULL, api_key varchar(130) NOT NULL, created_at timestamp)")
	exec("CREATE UNIQUE INDEX idx_banks_api_key ON banks (api_key)")
	exec("INSERT INTO banks (name, api_key) VALUES ('a', 'ms_old_a'), ('b', 'ms_old_b')")

	for range 2 { // the second start must not hash the hashes
		if err := repository.HashStoredAPIKeys(db); err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&model.Bank{}); err != nil {
			t.Fatal(err)
		}
	}
	if db.Migrator().HasColumn("banks", "api_key") || strings.Contains(storedBanks(t, db), "ms_old_") {
		t.Errorf("plain text keys remain: %s", storedBanks(t, db))
	}
	repo := repository.NewBankRepository(db)
	for _, name := range []string{"a", "b"} {
		bank, err := repo.FindByAPIKey("ms_old_" + name)
		if err != nil || bank.Name != name {
			t.Errorf("old key of bank %s: got %+v, %v", name, bank, err)
		}
	}
	testutil.Bank(t, db, "new") // the converted table accepts new banks
}
