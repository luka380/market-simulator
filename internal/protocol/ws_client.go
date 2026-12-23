package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// requestTimeout is how long an answer over a WebSocket may take.
const requestTimeout = 30 * time.Second

// ErrDisconnected means that the connection ended before the answer arrived.
var ErrDisconnected = errors.New("the WebSocket connection is closed")

// WSClient uses an exchange over one WebSocket connection. It offers the same
// methods as Client, and receives events.
type WSClient struct {
	conn      *websocket.Conn
	sendCh    chan []byte
	onEvent   func(event string, data json.RawMessage)
	pending   sync.Map // request ID → chan wsMessage
	nextID    atomic.Uint64
	done      chan struct{}
	closeOnce sync.Once
}

// wsMessage is anything the exchange sends: an answer or an event.
type wsMessage struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *WSError        `json:"error"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

// NewWSClient connects to an exchange and logs in. Use the dialer from
// NewWSDialer for any address that this service did not choose itself. onEvent
// receives the events one after another; it must not wait for an answer from
// this client.
func NewWSClient(dialer *websocket.Dialer, url, protocolKey string, onEvent func(event string, data json.RawMessage)) (*WSClient, error) {
	conn, _, err := dialer.Dial(url, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", url, err)
	}
	conn.SetReadLimit(maxResponseBytes)
	client := &WSClient{conn: conn, sendCh: make(chan []byte, 256), onEvent: onEvent, done: make(chan struct{})}
	go client.readPump()
	go client.writePump()

	var login struct{ Status string }
	if err := client.request("authenticate", map[string]string{"protocol_key": protocolKey}, &login); err != nil {
		client.Close()
		return nil, fmt.Errorf("log in: %w", err)
	}
	if login.Status != "authenticated" {
		client.Close()
		return nil, fmt.Errorf("log in: unexpected status %q", login.Status)
	}
	return client, nil
}

// request sends a method call, waits for its answer and decodes the result
// unless into is nil.
func (c *WSClient) request(method string, params, into any) error {
	call := WSRequest{ID: c.nextID.Add(1), Method: method}
	var err error
	if params != nil {
		if call.Params, err = json.Marshal(params); err != nil {
			return err
		}
	}
	message, err := json.Marshal(call)
	if err != nil {
		return err
	}
	answers := make(chan wsMessage, 1)
	c.pending.Store(call.ID, answers)
	defer c.pending.Delete(call.ID)

	timer := time.NewTimer(requestTimeout)
	defer timer.Stop()
	select {
	case c.sendCh <- message:
	case <-c.done:
		return ErrDisconnected
	case <-timer.C:
		return fmt.Errorf("%s: could not be sent in time", method)
	}
	select {
	case answer := <-answers:
		if answer.Error != nil {
			return &RemoteError{Code: answer.Error.Code, Message: answer.Error.Message}
		}
		if into == nil {
			return nil
		}
		return json.Unmarshal(answer.Result, into)
	case <-c.done:
		return ErrDisconnected
	case <-timer.C:
		return fmt.Errorf("%s: no answer in time", method)
	}
}

// Closed reports whether the connection has ended.
func (c *WSClient) Closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// ListStocks returns all stocks available on the exchange.
func (c *WSClient) ListStocks() ([]ProtocolStock, error) {
	var stocks []ProtocolStock
	err := c.request("list_stocks", nil, &stocks)
	return stocks, err
}

// Reserve reserves units at the current prices.
func (c *WSClient) Reserve(ticker, direction string, qty int64) (*ReserveResponse, error) {
	r := new(ReserveResponse)
	return r, c.request("reserve", ReserveRequest{Ticker: ticker, Direction: direction, Quantity: qty}, r)
}

type reservationParams struct {
	ReservationID uint64 `json:"reservation_id"`
	CallbackURL   string `json:"callback_url,omitempty"`
}

// GetReservation returns the state of a reservation.
func (c *WSClient) GetReservation(reservationID uint64) (*ReservationResponse, error) {
	r := new(ReservationResponse)
	return r, c.request("get_reservation", reservationParams{ReservationID: reservationID}, r)
}

// Confirm confirms a reservation, which starts its settlement.
func (c *WSClient) Confirm(reservationID uint64, callbackURL string) error {
	return c.request("confirm_reservation", reservationParams{reservationID, callbackURL}, nil)
}

// Cancel gives up a reservation.
func (c *WSClient) Cancel(reservationID uint64) error {
	return c.request("cancel_reservation", reservationParams{ReservationID: reservationID}, nil)
}

// PlaceOrder places an order.
func (c *WSClient) PlaceOrder(req OrderRequest) (*OrderResponse, error) {
	r := new(OrderResponse)
	return r, c.request("place_order", req, r)
}

type orderParams struct {
	OrderID uint64 `json:"order_id"`
}

// PollOrder returns the state of an order.
func (c *WSClient) PollOrder(orderID uint64) (*OrderResponse, error) {
	r := new(OrderResponse)
	return r, c.request("get_order", orderParams{orderID}, r)
}

// FindOrder returns the order with a client reference, or nil if there is none.
func (c *WSClient) FindOrder(reference string) (*OrderResponse, error) {
	var orders []OrderResponse
	err := c.request("list_orders", map[string]string{"client_reference": reference}, &orders)
	return withReference(orders, reference), err
}

// CancelOrder cancels what is left of an order.
func (c *WSClient) CancelOrder(orderID uint64) error {
	return c.request("cancel_order", orderParams{orderID}, nil)
}

// SendPayment pays for stock or accepts a reversal.
func (c *WSClient) SendPayment(req ReceivePaymentRequest) error {
	return c.request("receive_payment", req, nil)
}

// DeliverStock delivers sold stock or accepts a reversal.
func (c *WSClient) DeliverStock(req ReceiveStockRequest) error {
	return c.request("receive_stock", req, nil)
}

// Close ends the connection. It is safe to call twice.
func (c *WSClient) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

func (c *WSClient) readPump() {
	defer c.Close()
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var message wsMessage
		if err := json.Unmarshal(data, &message); err != nil {
			log.Printf("WARN: ws client: message that is not valid: %v", err)
			continue
		}
		if message.Event != "" {
			if c.onEvent != nil {
				c.onEvent(message.Event, message.Data)
			}
		} else if answers, ok := c.pending.LoadAndDelete(message.ID); ok {
			answers.(chan wsMessage) <- message
		}
	}
}

func (c *WSClient) writePump() {
	defer c.Close()
	for {
		select {
		case message := <-c.sendCh:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}
