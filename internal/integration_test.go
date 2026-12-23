package internal

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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
		&model.ExternalExchange{},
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
	agentRepo := repository.NewAgentRepository(db)
	engine := orderbook.NewEngine(db, obRepo, tradeRepo, listingRepo, agentRepo)
	marketSvc := service.NewMarketService(engine, db, resRepo, bankOrderRepo, resTTL)
	return marketSvc, obRepo
}

func buildEngine(db *gorm.DB) (*orderbook.Engine, *repository.AgentRepository) {
	obRepo := repository.NewOrderBookRepository(db)
	tradeRepo := repository.NewTradeRepository(db)
	listingRepo := repository.NewListingRepository(db)
	agentRepo := repository.NewAgentRepository(db)
	engine := orderbook.NewEngine(db, obRepo, tradeRepo, listingRepo, agentRepo)
	return engine, agentRepo
}

func seedTestAgent(t *testing.T, db *gorm.DB, name string, cash decimal.Decimal) model.SimAgent {
	t.Helper()
	agent := model.SimAgent{
		Name:          name,
		Archetype:     "day_trader",
		CashBalance:   cash,
		LockedCash:    decimal.Zero,
		RiskTolerance: decimal.NewFromFloat(0.5),
	}
	db.Create(&agent)
	return agent
}

func seedTestAgentWithHolding(t *testing.T, db *gorm.DB, name string, cash decimal.Decimal, listingID uint64, qty int64) model.SimAgent {
	t.Helper()
	agent := seedTestAgent(t, db, name, cash)
	holding := model.SimAgentHolding{
		AgentID:        agent.ID,
		ListingID:      listingID,
		Quantity:       qty,
		LockedQuantity: 0,
		AvgBuyPrice:    decimal.NewFromFloat(100.0),
	}
	db.Create(&holding)
	return agent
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
	if orderResult.Status != "filled" || orderResult.FilledQuantity != 50 {
		t.Errorf("sell order: status %s with %d filled, want filled with 50", orderResult.Status, orderResult.FilledQuantity)
	}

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

	// Check reservation is marked expired (design spec 5.4)
	res, _, err := marketSvc.GetReservation(bank.ID, result.ReservationID)
	if err != nil {
		t.Fatalf("GetReservation failed: %v", err)
	}
	if res.Status != "expired" {
		t.Errorf("expected reservation expired, got '%s'", res.Status)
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

func TestConservation_AgentCannotOverspend(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)

	// Agent with $1000 cash, locked = 0
	agent := seedTestAgent(t, db, "PoorAgent", decimal.NewFromFloat(1000.0))

	engine, agentRepo := buildEngine(db)

	// Try to buy 20 units at $100 each → $2000 total, more than $1000 cash
	price := decimal.NewFromFloat(100.0)
	agentID := agent.ID
	entry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "bid",
		OrderType:         "limit",
		Price:             &price,
		Quantity:          20,
		RemainingQuantity: 20,
		Status:            "active",
		Version:           1,
		AgentID:           &agentID,
	}

	_, _, err := engine.SubmitOrder(entry)
	if err == nil {
		t.Error("expected error for overspend, got nil")
	}

	// LockedCash must remain 0
	refreshed, dbErr := agentRepo.GetByID(agent.ID)
	if dbErr != nil {
		t.Fatalf("GetByID failed: %v", dbErr)
	}
	if !refreshed.LockedCash.IsZero() {
		t.Errorf("expected LockedCash=0 after failed order, got %s", refreshed.LockedCash)
	}
}

func TestConservation_AgentCannotShortSell(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)

	// Agent with cash but NO holdings for this listing
	agent := seedTestAgent(t, db, "NoSharesAgent", decimal.NewFromFloat(5000.0))

	engine, _ := buildEngine(db)

	price := decimal.NewFromFloat(100.0)
	agentID := agent.ID
	entry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "ask",
		OrderType:         "limit",
		Price:             &price,
		Quantity:          10,
		RemainingQuantity: 10,
		Status:            "active",
		Version:           1,
		AgentID:           &agentID,
	}

	_, _, err := engine.SubmitOrder(entry)
	if err == nil {
		t.Error("expected error for short sell with no holdings, got nil")
	}
}

func TestConservation_TradeSettlement(t *testing.T) {
	db := setupTestDB(t)
	listing := seedTestListing(t, db)

	// Buyer: $5000 cash, no holdings
	buyer := seedTestAgent(t, db, "Buyer", decimal.NewFromFloat(5000.0))
	// Seller: $1000 cash, 50 units holding
	seller := seedTestAgentWithHolding(t, db, "Seller", decimal.NewFromFloat(1000.0), listing.ID, 50)

	engine, agentRepo := buildEngine(db)

	// Seller places ask at $100 for 10 units → should lock 10 units
	askPrice := decimal.NewFromFloat(100.0)
	sellerID := seller.ID
	askEntry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "ask",
		OrderType:         "limit",
		Price:             &askPrice,
		Quantity:          10,
		RemainingQuantity: 10,
		Status:            "active",
		Version:           1,
		AgentID:           &sellerID,
	}
	_, _, err := engine.SubmitOrder(askEntry)
	if err != nil {
		t.Fatalf("seller ask failed: %v", err)
	}

	// Verify seller's holding is locked (10 units locked)
	sellerHolding, err := agentRepo.GetHolding(seller.ID, listing.ID)
	if err != nil {
		t.Fatalf("GetHolding for seller failed: %v", err)
	}
	if sellerHolding.LockedQuantity != 10 {
		t.Errorf("expected seller LockedQuantity=10 after ask, got %d", sellerHolding.LockedQuantity)
	}

	// Buyer places bid at $100 for 10 units → should match with seller's ask
	bidPrice := decimal.NewFromFloat(100.0)
	buyerID := buyer.ID
	bidEntry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "bid",
		OrderType:         "limit",
		Price:             &bidPrice,
		Quantity:          10,
		RemainingQuantity: 10,
		Status:            "active",
		Version:           1,
		AgentID:           &buyerID,
	}
	_, trades, err := engine.SubmitOrder(bidEntry)
	if err != nil {
		t.Fatalf("buyer bid failed: %v", err)
	}
	if len(trades) == 0 {
		t.Fatal("expected at least one trade to be recorded")
	}

	// Assert buyer: cash = $4000, locked = 0, holdings = 10
	refreshedBuyer, err := agentRepo.GetByID(buyer.ID)
	if err != nil {
		t.Fatalf("GetByID buyer failed: %v", err)
	}
	expectedBuyerCash := decimal.NewFromFloat(4000.0)
	if !refreshedBuyer.CashBalance.Equal(expectedBuyerCash) {
		t.Errorf("buyer CashBalance: expected %s, got %s", expectedBuyerCash, refreshedBuyer.CashBalance)
	}
	if !refreshedBuyer.LockedCash.IsZero() {
		t.Errorf("buyer LockedCash: expected 0, got %s", refreshedBuyer.LockedCash)
	}
	buyerHolding, err := agentRepo.GetHolding(buyer.ID, listing.ID)
	if err != nil {
		t.Fatalf("GetHolding buyer failed: %v", err)
	}
	if buyerHolding.Quantity != 10 {
		t.Errorf("buyer holdings: expected 10, got %d", buyerHolding.Quantity)
	}

	// Assert seller: cash = $2000, holdings = 40, locked = 0
	refreshedSeller, err := agentRepo.GetByID(seller.ID)
	if err != nil {
		t.Fatalf("GetByID seller failed: %v", err)
	}
	expectedSellerCash := decimal.NewFromFloat(2000.0)
	if !refreshedSeller.CashBalance.Equal(expectedSellerCash) {
		t.Errorf("seller CashBalance: expected %s, got %s", expectedSellerCash, refreshedSeller.CashBalance)
	}
	refreshedSellerHolding, err := agentRepo.GetHolding(seller.ID, listing.ID)
	if err != nil {
		t.Fatalf("GetHolding seller failed: %v", err)
	}
	if refreshedSellerHolding.Quantity != 40 {
		t.Errorf("seller holdings: expected 40, got %d", refreshedSellerHolding.Quantity)
	}
	if refreshedSellerHolding.LockedQuantity != 0 {
		t.Errorf("seller LockedQuantity: expected 0, got %d", refreshedSellerHolding.LockedQuantity)
	}

	// Assert total cash conserved: buyer($4000) + seller($2000) = $6000 = original $5000 + $1000
	totalCash := refreshedBuyer.CashBalance.Add(refreshedSeller.CashBalance)
	expectedTotal := decimal.NewFromFloat(6000.0)
	if !totalCash.Equal(expectedTotal) {
		t.Errorf("total cash conservation violated: expected %s, got %s", expectedTotal, totalCash)
	}
}

func TestProtocolReserveConfirmFlow(t *testing.T) {
	db := setupTestDB(t)

	// Seed exchange, stock, listing
	exchange := seedTestExchange(t, db)
	stock := &model.Stock{Ticker: "PROTO", Name: "Protocol Test Inc.", Sector: "Technology", OutstandingShares: 1000000, DividendYield: decimal.NewFromFloat(0.01)}
	db.Create(stock)
	listing := &model.Listing{
		SecurityID:   stock.ID,
		SecurityType: "stock",
		ExchangeID:   exchange.ID,
		Price:        decimal.NewFromFloat(50.0),
		High:         decimal.NewFromFloat(50.0),
		Low:          decimal.NewFromFloat(50.0),
		Version:      1,
	}
	db.Create(listing)

	// Register a bank
	bank := seedTestBank(t, db, "ProtocolBank")

	// Seed ask entries on the order book
	askPrice := decimal.NewFromFloat(50.0)
	entry := &model.OrderBookEntry{
		ListingID:         listing.ID,
		Direction:         "ask",
		OrderType:         "limit",
		Price:             &askPrice,
		Quantity:          30,
		RemainingQuantity: 30,
		Status:            "active",
		Version:           1,
	}
	db.Create(entry)

	marketSvc, _ := buildServices(db, 30*time.Second)

	// Reserve (same path the protocol handler uses)
	reserveResult, err := marketSvc.Reserve(bank.ID, listing.ID, "buy", 30)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	if reserveResult.TotalQuantity != 30 {
		t.Errorf("expected 30 reserved, got %d", reserveResult.TotalQuantity)
	}
	if reserveResult.TotalPrice.IsZero() {
		t.Error("expected non-zero total price")
	}

	// Confirm
	if err := marketSvc.Confirm(bank.ID, reserveResult.ReservationID); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}

	// Verify reservation status is "confirmed"
	res, _, err := marketSvc.GetReservation(bank.ID, reserveResult.ReservationID)
	if err != nil {
		t.Fatalf("GetReservation failed: %v", err)
	}
	if res.Status != "confirmed" {
		t.Errorf("expected reservation status 'confirmed', got '%s'", res.Status)
	}
}

func TestExternalExchangeRegistration(t *testing.T) {
	db := setupTestDB(t)

	extRepo := repository.NewExternalExchangeRepository(db)

	// Create a bank
	bank := seedTestBank(t, db, "ExtTestBank")

	// Create an ExternalExchange with source "bank"
	ext := &model.ExternalExchange{
		Name:        "Partner Exchange",
		BaseURL:     "https://partner.example.com/protocol",
		Source:      "bank",
		BankID:      &bank.ID,
		ProtocolKey: "dep_test_key_1234",
		Active:      true,
	}
	if err := extRepo.Create(ext); err != nil {
		t.Fatalf("Create ExternalExchange failed: %v", err)
	}

	// List active exchanges — verify count is 1
	active, err := extRepo.ListActive()
	if err != nil {
		t.Fatalf("ListActive failed: %v", err)
	}
	if len(active) != 1 {
		t.Errorf("expected 1 active exchange, got %d", len(active))
	}

	// Deactivate
	if err := extRepo.Deactivate(ext.ID, &bank.ID); err != nil {
		t.Fatalf("Deactivate failed: %v", err)
	}

	// List active exchanges — verify count is 0
	active, err = extRepo.ListActive()
	if err != nil {
		t.Fatalf("ListActive after deactivate failed: %v", err)
	}
	if len(active) != 0 {
		t.Errorf("expected 0 active exchanges after deactivate, got %d", len(active))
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

func TestWSManagerBroadcast(t *testing.T) {
	manager := protocol.NewWSManager()

	// Verify empty manager doesn't panic
	manager.BroadcastToExchange(1, protocol.WSEvent{Event: "price_update", Data: "test"}, "APXT")
	manager.SendToBank(1, protocol.WSEvent{Event: "order_fill", Data: "test"})

	if manager.IsBankConnected(1) {
		t.Error("expected no bank connected")
	}
}

func TestWSMessageSerialization(t *testing.T) {
	// Test request serialization
	req := protocol.WSRequest{ID: 1, Method: "list_stocks"}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded protocol.WSRequest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ID != 1 || decoded.Method != "list_stocks" {
		t.Errorf("unexpected: %+v", decoded)
	}

	// Test event serialization
	event := protocol.WSEvent{Event: "price_update", Data: map[string]string{"ticker": "APXT"}}
	data, err = json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var decodedEvent protocol.WSEvent
	if err := json.Unmarshal(data, &decodedEvent); err != nil {
		t.Fatal(err)
	}
	if decodedEvent.Event != "price_update" {
		t.Errorf("expected price_update, got %s", decodedEvent.Event)
	}
}
