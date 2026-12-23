package protocol

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// WSClient is a WebSocket client for connecting to external exchanges.
type WSClient struct {
	conn        *websocket.Conn
	protocolKey string
	wsURL       string
	sendCh      chan []byte
	handlers    map[string]func(json.RawMessage) // event type → handler
	pendingReqs sync.Map                          // id → chan WSResponse
	nextID      atomic.Uint64
	done        chan struct{}
	closeOnce   sync.Once
	mu          sync.Mutex
}

// NewWSClient creates a new WebSocket client and connects to the exchange.
func NewWSClient(wsURL, protocolKey string) (*WSClient, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("ws dial %s: %w", wsURL, err)
	}

	client := &WSClient{
		conn:        conn,
		protocolKey: protocolKey,
		wsURL:       wsURL,
		sendCh:      make(chan []byte, 256),
		handlers:    make(map[string]func(json.RawMessage)),
		done:        make(chan struct{}),
	}

	go client.readPump()
	go client.writePump()

	// Authenticate
	result, err := client.Request("authenticate", map[string]string{"protocol_key": protocolKey})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("ws authenticate: %w", err)
	}

	var authResult struct {
		Status string `json:"status"`
	}
	json.Unmarshal(result, &authResult)
	if authResult.Status != "authenticated" {
		conn.Close()
		return nil, fmt.Errorf("ws authentication failed")
	}

	return client, nil
}

// Request sends a method call and waits for the correlated response.
func (c *WSClient) Request(method string, params interface{}) (json.RawMessage, error) {
	id := c.nextID.Add(1)

	respCh := make(chan WSResponse, 1)
	c.pendingReqs.Store(id, respCh)
	defer c.pendingReqs.Delete(id)

	req := WSRequest{ID: id, Method: method}
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		req.Params = data
	}

	msg, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	select {
	case c.sendCh <- msg:
	case <-c.done:
		return nil, fmt.Errorf("connection closed")
	}

	// Wait for response with timeout
	select {
	case resp := <-respCh:
		if resp.Error != nil {
			return nil, fmt.Errorf("%s: %s", resp.Error.Code, resp.Error.Message)
		}
		data, _ := json.Marshal(resp.Result)
		return data, nil
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("request timeout for method %s", method)
	case <-c.done:
		return nil, fmt.Errorf("connection closed")
	}
}

// Subscribe subscribes to event channels for the given tickers.
func (c *WSClient) Subscribe(channels, tickers []string) error {
	_, err := c.Request("subscribe", map[string]interface{}{
		"channels": channels,
		"tickers":  tickers,
	})
	return err
}

// OnEvent registers a handler for a specific event type.
func (c *WSClient) OnEvent(eventType string, handler func(json.RawMessage)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers[eventType] = handler
}

// ListStocks calls list_stocks on the remote exchange.
func (c *WSClient) ListStocks() ([]ProtocolStock, error) {
	data, err := c.Request("list_stocks", nil)
	if err != nil {
		return nil, err
	}
	var stocks []ProtocolStock
	if err := json.Unmarshal(data, &stocks); err != nil {
		return nil, err
	}
	return stocks, nil
}

// Reserve calls reserve on the remote exchange.
func (c *WSClient) Reserve(ticker, direction string, qty int64) (*ReserveResponse, error) {
	data, err := c.Request("reserve", ReserveRequest{Ticker: ticker, Direction: direction, Quantity: qty})
	if err != nil {
		return nil, err
	}
	var resp ReserveResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Confirm confirms a reservation.
func (c *WSClient) Confirm(reservationID uint64, callbackURL string) error {
	_, err := c.Request("confirm_reservation", map[string]interface{}{
		"reservation_id": reservationID,
		"callback_url":   callbackURL,
	})
	return err
}

// Cancel cancels a reservation.
func (c *WSClient) Cancel(reservationID uint64) error {
	_, err := c.Request("cancel_reservation", map[string]interface{}{"reservation_id": reservationID})
	return err
}

// Close shuts down the WebSocket client.
func (c *WSClient) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

// --- Internal pumps ---

func (c *WSClient) readPump() {
	defer c.Close()
	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			return
		}

		// Try to parse as response (has "id" field)
		var resp WSResponse
		if json.Unmarshal(message, &resp) == nil && resp.ID > 0 {
			if ch, ok := c.pendingReqs.Load(resp.ID); ok {
				ch.(chan WSResponse) <- resp
			}
			continue
		}

		// Try to parse as event (has "event" field)
		var event WSEvent
		if json.Unmarshal(message, &event) == nil && event.Event != "" {
			c.mu.Lock()
			handler, ok := c.handlers[event.Event]
			c.mu.Unlock()
			if ok {
				data, _ := json.Marshal(event.Data)
				handler(data)
			}
		}
	}
}

func (c *WSClient) writePump() {
	for {
		select {
		case msg := <-c.sendCh:
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}
