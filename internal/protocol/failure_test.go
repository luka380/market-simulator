package protocol_test

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/protocol"
)

// failOnce lets the next insert of an order book entry fail, as if the database
// or the service had stopped there.
func failOnce(t *testing.T, db *gorm.DB) {
	t.Helper()
	failed := false
	if err := db.Callback().Create().Before("gorm:create").Register("test:fail", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*model.OrderBookEntry); ok && !failed {
			failed = true
			_ = tx.AddError(errors.New("the database is gone"))
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedStopOrderIsNotLost(t *testing.T) {
	x := newExchange(t)
	x.quote("bid", "99", 5)
	_, stop := x.place(x.bank.APIKey, `{"ticker":"TST","direction":"sell","order_type":"stop","quantity":5,"stop_value":"100"}`)
	failOnce(t, x.db)
	if _, err := x.engine.CheckAndTriggerStops(x.listing.ID); err != nil {
		t.Log(err)
	}
	if _, err := x.engine.CheckAndTriggerStops(x.listing.ID); err != nil { // the next tick
		t.Fatal(err)
	}
	order, err := protocol.NewClient(local, x.url, x.bank.APIKey).PollOrder(stop.OrderID)
	if err != nil || order.Status != "filled" {
		t.Errorf("the stop order: %+v, %v", order, err)
	}
}
