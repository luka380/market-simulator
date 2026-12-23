package protocol

import (
	"fmt"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/market-simulator/internal/middleware"
)

// CallbackHandler acknowledges deliveries from exchanges on which this service
// is the client. The IDs in these messages belong to the remote exchange, and
// the routes are not authenticated, so they must never change the settlements
// this service keeps as a provider.
type CallbackHandler struct{}

func NewCallbackHandler() *CallbackHandler {
	return &CallbackHandler{}
}

// origin names the reservation or order that a message belongs to.
func origin(reservationID, orderID *uint64) string {
	if reservationID != nil {
		return fmt.Sprintf("reservation %d", *reservationID)
	}
	if orderID != nil {
		return fmt.Sprintf("order %d", *orderID)
	}
	return "no reservation or order"
}

// ReceiveStock handles POST /protocol/receive-stock
func (h *CallbackHandler) ReceiveStock(c *gin.Context) {
	var req ReceiveStockRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if req.Type == "delivery" {
		log.Printf("received stock delivery: %s x%d @ %s (%s)",
			req.Ticker, req.Quantity, req.Price.String(), origin(req.ReservationID, req.OrderID))
	} else if req.Type == "reversal" {
		log.Printf("received stock reversal: %s x%d", req.Ticker, req.Quantity)
	}

	middleware.ApiSuccess(c, SettlementResponse{Status: "accepted"})
}

// ReceivePayment handles POST /protocol/receive-payment
func (h *CallbackHandler) ReceivePayment(c *gin.Context) {
	var req ReceivePaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	if req.Type == "payment" {
		log.Printf("received payment: %s %s (%s)",
			req.Amount.String(), req.Currency, origin(req.ReservationID, req.OrderID))
	} else if req.Type == "reversal" {
		log.Printf("received payment reversal: %s %s", req.Amount.String(), req.Currency)
	}

	middleware.ApiSuccess(c, SettlementResponse{Status: "accepted"})
}

// WebhookOrderFill handles POST /protocol/webhook/order-fill
func (h *CallbackHandler) WebhookOrderFill(c *gin.Context) {
	var webhook OrderFillWebhook
	if err := c.ShouldBindJSON(&webhook); err != nil {
		middleware.ApiError(c, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	log.Printf("webhook: order %d filled %d @ %s, status=%s",
		webhook.OrderID, webhook.Fill.Quantity, webhook.Fill.Price.String(), webhook.OrderStatus)
	middleware.ApiSuccess(c, SettlementResponse{Status: "accepted"})
}
