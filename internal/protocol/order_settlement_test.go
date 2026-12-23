package protocol_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
	"github.com/market-simulator/internal/testutil"
)

// waitOrder polls until an order has this state.
func (x *exchange) waitOrder(orderID uint64, status string, filled int64) {
	x.t.Helper()
	var order model.BankOrder
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		order = model.BankOrder{}
		x.db.Limit(1).Find(&order, orderID)
		if order.Status == status && order.FilledQuantity == filled {
			return
		}
	}
	x.t.Fatalf("order is %s with %d filled, want %s with %d", order.Status, order.FilledQuantity, status, filled)
}

// waitFill polls until the settlement of an order's fill has this status.
func (x *exchange) waitFill(orderID uint64, number int, want string) model.ProtocolSettlement {
	x.t.Helper()
	var list []model.ProtocolSettlement
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		list = nil
		x.db.Where("order_id = ?", orderID).Order("id").Find(&list)
		if len(list) > number && list[number].Status == want {
			return list[number]
		}
	}
	x.t.Fatalf("settlements %+v, want number %d to be %s", list, number, want)
	return model.ProtocolSettlement{}
}

func TestEveryFillOfABuyOrderIsPaid(t *testing.T) {
	x := newExchange(t)
	back := newCounterparty(t, http.StatusOK)
	client := protocol.NewClient(local, x.url, x.bank.APIKey)
	order := x.order(x.bank.APIKey, "buy", "101", 8, back.URL)
	x.quote("ask", "100", 3) // agent 1; trades at the price of the waiting order
	x.quote("ask", "101", 3) // agent 2
	first, second := x.waitFill(order.OrderID, 0, "stock_delivered"), x.waitFill(order.OrderID, 1, "stock_delivered")
	back.waitMessage(t, "/receive-stock", "delivery")
	var delivery protocol.ReceiveStockRequest
	back.received(t, "/receive-stock", &delivery)
	if *delivery.OrderID != order.OrderID || delivery.ReservationID != nil || delivery.SettlementID == nil || delivery.Quantity != 3 {
		t.Errorf("unexpected delivery: %+v", delivery)
	}

	pay := func(ref protocol.SettlementReference) error {
		return client.SendPayment(protocol.ReceivePaymentRequest{SettlementReference: ref, Amount: testutil.Dec("303"), Currency: "USD", Type: "payment"})
	}
	if err := pay(protocol.SettlementReference{OrderID: &order.OrderID, SettlementID: &second.ID}); err != nil {
		t.Fatal(err)
	}
	x.waitFill(order.OrderID, 1, "settled")
	x.waitFill(order.OrderID, 0, "stock_delivered")
	// The specification knows only the order; then the oldest open fill is meant.
	if err := pay(protocol.SettlementReference{OrderID: &order.OrderID}); err != nil {
		t.Fatal(err)
	}
	x.waitFill(order.OrderID, 0, "settled")
	if err := pay(protocol.SettlementReference{OrderID: &order.OrderID, SettlementID: &first.ID}); err == nil {
		t.Error("a fill was paid twice")
	}
	x.waitOrder(order.OrderID, "partial", 6)
	for agent := uint64(1); agent <= 2; agent++ {
		a := testutil.LoadAgent(t, x.db, agent)
		testutil.WantDecimal(t, "cash", a.CashBalance, "1000303")
		testutil.WantDecimal(t, "locked", a.LockedCash, "0")
	}
}

func TestSellOrderIsPaidAndThenDelivered(t *testing.T) {
	x := newExchange(t)
	back := newCounterparty(t, http.StatusOK)
	x.quote("bid", "99", 5)
	order := x.order(x.bank.APIKey, "sell", "99", 5, back.URL)
	s := x.waitFill(order.OrderID, 0, "payment_sent")
	var payment protocol.ReceivePaymentRequest
	back.received(t, "/receive-payment", &payment)
	testutil.WantDecimal(t, "payment", payment.Amount, "495")
	if h := testutil.LoadHolding(t, x.db, 1, x.listing.ID); h.Quantity != 10 || h.LockedQuantity != 5 {
		t.Errorf("the buyer holds %d, %d of them locked", h.Quantity, h.LockedQuantity)
	}
	if err := protocol.NewClient(local, x.url, x.bank.APIKey).DeliverStock(protocol.ReceiveStockRequest{
		SettlementReference: protocol.SettlementReference{OrderID: &order.OrderID, SettlementID: &s.ID},
		Ticker:              "TST", Quantity: 5, Price: s.Price, TotalCost: s.TotalCost, Type: "delivery",
	}); err != nil {
		t.Fatal(err)
	}
	x.waitFill(order.OrderID, 0, "settled")
	if h := testutil.LoadHolding(t, x.db, 1, x.listing.ID); h.LockedQuantity != 0 {
		t.Error("the buyer still cannot use its units")
	}
}

func TestUnsettledFillIsTakenBack(t *testing.T) {
	for direction, path := range map[string]string{"buy": "/receive-stock", "sell": "/receive-payment"} {
		t.Run(direction, func(t *testing.T) {
			x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 300 * time.Millisecond})
			back := newCounterparty(t, http.StatusOK)
			c := x.dial()
			c.login(testutil.Bank(t, x.db, "watcher").APIKey)
			c.call("subscribe", map[string]any{"channels": []string{"trade"}, "tickers": []string{"TST"}})
			agentSide := map[string]string{"buy": "ask", "sell": "bid"}[direction]
			x.quote(agentSide, "100", 5)
			order := x.order(x.bank.APIKey, direction, "100", 7, back.URL)
			back.waitMessage(t, path, map[string]string{"buy": "delivery", "sell": "payment"}[direction])
			time.Sleep(350 * time.Millisecond) // the client does nothing
			if err := x.settlements.FailOverdue(); err != nil {
				t.Fatal(err)
			}
			x.waitOrder(order.OrderID, "cancelled", 0)
			back.waitMessage(t, path, "reversal")
			agent, held := testutil.LoadAgent(t, x.db, 1), testutil.LoadHolding(t, x.db, 1, x.listing.ID)
			if agent.CashBalance.String() != "1000000" || !agent.LockedCash.IsZero() || held.Quantity != 5 || held.LockedQuantity != 0 {
				t.Errorf("agent has %s (%s locked) and %d units (%d locked)", agent.CashBalance, agent.LockedCash, held.Quantity, held.LockedQuantity)
			}
			var event tradeEvent
			c.event("trade", &event)
			c.call("list_stocks", nil)
			if len(c.events) != 0 {
				t.Errorf("the compensating trade was announced: %s", c.events)
			}
		})
	}
}

func TestBothBanksAreToldWhenOneDoesNotPay(t *testing.T) {
	x := newExchangeWith(t, settings{callbacks: local, limit: 1000, timeout: 300 * time.Millisecond})
	seller := testutil.Bank(t, x.db, "seller")
	buyerServer, sellerServer := newCounterparty(t, http.StatusOK), newCounterparty(t, http.StatusOK)
	sell := x.order(seller.APIKey, "sell", "100", 5, sellerServer.URL)
	buy := x.order(x.bank.APIKey, "buy", "100", 5, buyerServer.URL)
	s := x.waitFill(sell.OrderID, 0, "payment_sent")
	if err := protocol.NewClient(local, x.url, seller.APIKey).DeliverStock(protocol.ReceiveStockRequest{
		SettlementReference: protocol.SettlementReference{OrderID: &sell.OrderID}, Ticker: "TST", Quantity: 5, Price: s.Price, TotalCost: s.TotalCost, Type: "delivery",
	}); err != nil {
		t.Fatal(err)
	}
	x.waitFill(sell.OrderID, 0, "stock_received")
	time.Sleep(350 * time.Millisecond)
	if err := x.settlements.FailOverdue(); err != nil {
		t.Fatal(err)
	}
	buyerServer.waitMessage(t, "/receive-stock", "reversal")
	sellerServer.waitMessage(t, "/receive-payment", "reversal")
	x.waitOrder(buy.OrderID, "cancelled", 0)
	x.waitOrder(sell.OrderID, "active", 0)
}
