package internal

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}

	err = db.AutoMigrate(
		&model.StockExchange{},
		&model.Stock{},
		&model.Listing{},
		&model.OrderBookEntry{},
		&model.Trade{},
		&model.Bank{},
		&model.BankOrder{},
		&model.BankOrderFill{},
		&model.Reservation{},
		&model.ReservationMatch{},
		&model.SimAgent{},
		&model.SimAgentHolding{},
		&model.SystemSetting{},
	)
	if err != nil {
		t.Fatalf("auto-migrate failed: %v", err)
	}
	return db
}

// seedTestExchange seeds a minimal StockExchange required by Listing's foreign key.
func seedTestExchange(t *testing.T, db *gorm.DB) model.StockExchange {
	t.Helper()
	exchange := model.StockExchange{
		Name:      "Test Exchange",
		Acronym:   "TST",
		MICCode:   "XTEST",
		Polity:    "Testland",
		Currency:  "USD",
		TimeZone:  "UTC",
		OpenTime:  "09:00",
		CloseTime: "17:00",
	}
	db.Create(&exchange)
	return exchange
}

func seedTestListing(t *testing.T, db *gorm.DB) model.Listing {
	t.Helper()
	exchange := seedTestExchange(t, db)
	listing := model.Listing{
		SecurityID:   1,
		SecurityType: "stock",
		ExchangeID:   exchange.ID,
		Price:        decimal.NewFromFloat(100.0),
		High:         decimal.NewFromFloat(100.0),
		Low:          decimal.NewFromFloat(100.0),
		Version:      1,
	}
	db.Create(&listing)
	return listing
}

func seedTestBank(t *testing.T, db *gorm.DB, name string) model.Bank {
	t.Helper()
	bank := model.Bank{Name: name, APIKey: "ms_test_" + name}
	db.Create(&bank)
	return bank
}

func buildServices(db *gorm.DB, resTTL time.Duration) (*service.MarketService, *repository.OrderBookRepository) {
	obRepo := repository.NewOrderBookRepository(db)
	tradeRepo := repository.NewTradeRepository(db)
	listingRepo := repository.NewListingRepository(db)
	resRepo := repository.NewReservationRepository(db)
	bankOrderRepo := repository.NewBankOrderRepository(db)
	engine := orderbook.NewEngine(db, obRepo, tradeRepo, listingRepo)
	marketSvc := service.NewMarketService(engine, db, obRepo, resRepo, bankOrderRepo, resTTL)
	return marketSvc, obRepo
}

func TestFullTradingFlow(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bankA := seedTestBank(t, db, "BankA")
	bankB := seedTestBank(t, db, "BankB")

	marketSvc, _ := buildServices(db, 30*time.Second)

	// Bank A places a sell limit order (50 units at $100)
	limitVal := decimal.NewFromFloat(100.0)
	sellReq := service.PlaceOrderRequest{
		ListingID:  listing.ID,
		Direction:  "sell",
		OrderType:  "limit",
		Quantity:   50,
		LimitValue: &limitVal,
	}
	sellResult, err := marketSvc.PlaceOrder(bankA.ID, sellReq)
	if err != nil {
		t.Fatalf("PlaceOrder sell failed: %v", err)
	}
	if sellResult.Status != "active" {
		t.Errorf("expected sell order status 'active', got '%s'", sellResult.Status)
	}

	// Bank B reserves a buy (50 units) — matches against Bank A's ask
	reserveResult, err := marketSvc.Reserve(bankB.ID, listing.ID, "buy", 50)
	if err != nil {
		t.Fatalf("Reserve buy failed: %v", err)
	}
	if reserveResult.TotalQuantity != 50 {
		t.Errorf("expected 50 reserved, got %d", reserveResult.TotalQuantity)
	}
	if reserveResult.TotalPrice.IsZero() {
		t.Error("expected non-zero total price for reservation")
	}

	// Bank B confirms
	if err := marketSvc.Confirm(bankB.ID, reserveResult.ReservationID); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}

	// Bank A polls its order — should show the entry is filled
	orderResult, err := marketSvc.GetOrder(bankA.ID, sellResult.OrderID)
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	t.Logf("Sell order status: %s, filled: %d", orderResult.Status, orderResult.FilledQuantity)

	// Verify trades were created
	var trades []model.Trade
	db.Find(&trades)
	if len(trades) == 0 {
		t.Error("expected at least one trade to be recorded")
	}

	// Check the reservation is now confirmed
	res, _, err := marketSvc.GetReservation(bankB.ID, reserveResult.ReservationID)
	if err != nil {
		t.Fatalf("GetReservation failed: %v", err)
	}
	if res.Status != "confirmed" {
		t.Errorf("expected reservation status 'confirmed', got '%s'", res.Status)
	}
}

func TestReservationExpiry(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bank := seedTestBank(t, db, "TestBank")

	marketSvc, _ := buildServices(db, 1*time.Millisecond)

	// Seed an ask on the order book directly (no bank order needed for this test)
	price := decimal.NewFromFloat(100.0)
	entry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "ask",
		OrderType:         "limit",
		Price:             &price,
		Quantity:          50,
		RemainingQuantity: 50,
		Status:            "active",
		Version:           1,
	}
	db.Create(entry)

	// Reserve — TTL is 1ms so it will expire almost immediately
	result, err := marketSvc.Reserve(bank.ID, listing.ID, "buy", 50)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}

	// Wait for TTL to lapse
	time.Sleep(10 * time.Millisecond)

	// Run expiry cleanup
	if err := marketSvc.ExpireReservations(); err != nil {
		t.Fatalf("ExpireReservations failed: %v", err)
	}

	// Check reservation is cancelled
	res, _, err := marketSvc.GetReservation(bank.ID, result.ReservationID)
	if err != nil {
		t.Fatalf("GetReservation failed: %v", err)
	}
	if res.Status != "cancelled" {
		t.Errorf("expected reservation cancelled, got '%s'", res.Status)
	}

	// Check that the order book entry was restored to active status
	var restored model.OrderBookEntry
	db.First(&restored, entry.ID)
	if restored.Status != "active" {
		t.Errorf("expected entry restored to 'active' after expiry, got '%s'", restored.Status)
	}
}

func TestOrderCancellation(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bank := seedTestBank(t, db, "TestBank")

	marketSvc, _ := buildServices(db, 30*time.Second)

	// Place a limit buy order that won't match (no asks on the book)
	limitVal := decimal.NewFromFloat(99.0)
	req := service.PlaceOrderRequest{
		ListingID:  listing.ID,
		Direction:  "buy",
		OrderType:  "limit",
		Quantity:   100,
		LimitValue: &limitVal,
	}
	result, err := marketSvc.PlaceOrder(bank.ID, req)
	if err != nil {
		t.Fatalf("PlaceOrder failed: %v", err)
	}
	if result.Status != "active" {
		t.Errorf("expected order status 'active' after placement, got '%s'", result.Status)
	}

	// Cancel the order
	if err := marketSvc.CancelOrder(bank.ID, result.OrderID); err != nil {
		t.Fatalf("CancelOrder failed: %v", err)
	}

	// Verify the order is cancelled
	cancelled, err := marketSvc.GetOrder(bank.ID, result.OrderID)
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	if cancelled.Status != "cancelled" {
		t.Errorf("expected cancelled, got '%s'", cancelled.Status)
	}
}

func TestReservationCancel(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bank := seedTestBank(t, db, "TestBank")

	marketSvc, _ := buildServices(db, 30*time.Second)

	// Seed an ask
	price := decimal.NewFromFloat(105.0)
	entry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "ask",
		OrderType:         "limit",
		Price:             &price,
		Quantity:          20,
		RemainingQuantity: 20,
		Status:            "active",
		Version:           1,
	}
	db.Create(entry)

	// Reserve
	result, err := marketSvc.Reserve(bank.ID, listing.ID, "buy", 20)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}

	// Entry should now be reserved
	var reserved model.OrderBookEntry
	db.First(&reserved, entry.ID)
	if reserved.Status != "reserved" {
		t.Errorf("expected entry status 'reserved' after reserve, got '%s'", reserved.Status)
	}

	// Cancel the reservation
	if err := marketSvc.Cancel(bank.ID, result.ReservationID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}

	// Reservation should be cancelled
	res, _, err := marketSvc.GetReservation(bank.ID, result.ReservationID)
	if err != nil {
		t.Fatalf("GetReservation after cancel failed: %v", err)
	}
	if res.Status != "cancelled" {
		t.Errorf("expected reservation 'cancelled', got '%s'", res.Status)
	}

	// Entry should be restored to active
	var active model.OrderBookEntry
	db.First(&active, entry.ID)
	if active.Status != "active" {
		t.Errorf("expected entry 'active' after cancel, got '%s'", active.Status)
	}
}

func TestReserveInsufficientLiquidity(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bank := seedTestBank(t, db, "TestBank")

	marketSvc, _ := buildServices(db, 30*time.Second)

	// No asks on the book — reserve should fail
	_, err := marketSvc.Reserve(bank.ID, listing.ID, "buy", 10)
	if err == nil {
		t.Error("expected error when reserving with no liquidity, got nil")
	}
}

func TestListOrders(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)
	bank := seedTestBank(t, db, "TestBank")

	marketSvc, _ := buildServices(db, 30*time.Second)

	// Place two orders
	for _, price := range []float64{95.0, 96.0} {
		lv := decimal.NewFromFloat(price)
		_, err := marketSvc.PlaceOrder(bank.ID, service.PlaceOrderRequest{
			ListingID:  listing.ID,
			Direction:  "buy",
			OrderType:  "limit",
			Quantity:   10,
			LimitValue: &lv,
		})
		if err != nil {
			t.Fatalf("PlaceOrder failed: %v", err)
		}
	}

	orders, err := marketSvc.ListOrders(bank.ID, repository.BankOrderFilters{})
	if err != nil {
		t.Fatalf("ListOrders failed: %v", err)
	}
	if len(orders) != 2 {
		t.Errorf("expected 2 orders, got %d", len(orders))
	}
}

func TestMultiExchangeStockListings(t *testing.T) {
	db := setupTestDB(t)

	// Create two exchanges
	nyse := &model.StockExchange{Name: "Test NYSE", Acronym: "TNYSE", MICCode: "TNYSE", Polity: "US", Currency: "USD", TimeZone: "America/New_York", OpenTime: "09:30", CloseTime: "16:00"}
	lse := &model.StockExchange{Name: "Test LSE", Acronym: "TLSE", MICCode: "TLSE", Polity: "GB", Currency: "GBP", TimeZone: "Europe/London", OpenTime: "08:00", CloseTime: "16:30"}
	db.Create(nyse)
	db.Create(lse)

	// Create a stock (no ExchangeID)
	stock := &model.Stock{Ticker: "MTEST", Name: "Multi Exchange Test", Sector: "Technology", OutstandingShares: 1000000, DividendYield: decimal.NewFromFloat(0.02)}
	db.Create(stock)

	// Create two listings for the same stock on different exchanges
	listing1 := &model.Listing{SecurityID: stock.ID, SecurityType: "stock", ExchangeID: nyse.ID, Price: decimal.NewFromFloat(100.0)}
	listing2 := &model.Listing{SecurityID: stock.ID, SecurityType: "stock", ExchangeID: lse.ID, Price: decimal.NewFromFloat(100.0)}
	db.Create(listing1)
	db.Create(listing2)

	// Verify both listings exist
	var listings []model.Listing
	db.Where("security_id = ? AND security_type = 'stock'", stock.ID).Find(&listings)
	if len(listings) != 2 {
		t.Fatalf("expected 2 listings, got %d", len(listings))
	}

	if listings[0].ExchangeID == listings[1].ExchangeID {
		t.Error("expected listings on different exchanges")
	}
}

func TestFastModeMultiplier(t *testing.T) {
	db := setupTestDB(t)

	settingRepo := repository.NewSystemSettingRepository(db)

	// Set to 2.5
	err := settingRepo.Set("fast_mode_multiplier", "2.50")
	if err != nil {
		t.Fatalf("failed to set fast_mode_multiplier: %v", err)
	}

	val, err := settingRepo.Get("fast_mode_multiplier")
	if err != nil {
		t.Fatalf("failed to get fast_mode_multiplier: %v", err)
	}
	if val != "2.50" {
		t.Errorf("expected 2.50, got %s", val)
	}
}
