package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// maxResponseBytes limits what is read from another system.
const maxResponseBytes = 10 << 20

// RemoteError is a request that the other system answered with an error. Other
// errors mean that nobody knows whether it was carried out.
type RemoteError struct {
	Status        int // HTTP status, zero over a WebSocket
	Code, Message string
}

func (e *RemoteError) Error() string { return e.Code + ": " + e.Message }

// Refused reports whether err is the other system's final word: repeating the
// request would not help.
func Refused(err error) bool {
	var remote *RemoteError
	return errors.As(err, &remote) && remote.Status < 500 && remote.Code != "internal_error" && remote.Code != "rate_limited" ||
		HasCode(err, "settlement_failed")
}

// HasCode reports whether the other system answered with this error code.
func HasCode(err error, code string) bool {
	var remote *RemoteError
	return errors.As(err, &remote) && remote.Code == code
}

// Client calls an exchange, or a client of this one, over REST.
type Client struct {
	httpClient  *http.Client
	baseURL     string
	protocolKey string
}

// NewClient returns a client for the exchange at baseURL. Use the HTTP client
// from NewHTTPClient for any address that this service did not choose itself.
func NewClient(httpClient *http.Client, baseURL, protocolKey string) *Client {
	return &Client{
		httpClient:  httpClient,
		baseURL:     baseURL,
		protocolKey: protocolKey,
	}
}

func (c *Client) doRequest(method, path string, body interface{}, result interface{}) error {
	address := c.baseURL + path
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reqBody = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, address, reqBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Protocol-Key", c.protocolKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= 300 {
		var errResp struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(respBody, &errResp) == nil && errResp.Error.Code != "" {
			return &RemoteError{resp.StatusCode, errResp.Error.Code, errResp.Error.Message}
		}
		return &RemoteError{resp.StatusCode, "http_error", fmt.Sprintf("%s: %.200s", resp.Status, respBody)}
	}

	if result != nil {
		var wrapper struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(respBody, &wrapper); err != nil {
			return fmt.Errorf("unmarshal wrapper: %w", err)
		}
		if err := json.Unmarshal(wrapper.Data, result); err != nil {
			return fmt.Errorf("unmarshal data: %w", err)
		}
	}
	return nil
}

// ListStocks returns all stocks available on the remote exchange.
func (c *Client) ListStocks() ([]ProtocolStock, error) {
	var stocks []ProtocolStock
	err := c.doRequest("GET", "/stocks", nil, &stocks)
	return stocks, err
}

// Reserve creates a reservation on the remote exchange for the given ticker, direction, and quantity.
func (c *Client) Reserve(ticker, direction string, qty int64) (*ReserveResponse, error) {
	var r ReserveResponse
	err := c.doRequest("POST", "/reserve", ReserveRequest{
		Ticker:    ticker,
		Direction: direction,
		Quantity:  qty,
	}, &r)
	return &r, err
}

// GetReservation returns the state of a reservation.
func (c *Client) GetReservation(reservationID uint64) (*ReservationResponse, error) {
	var r ReservationResponse
	err := c.doRequest("GET", fmt.Sprintf("/reserve/%d", reservationID), nil, &r)
	return &r, err
}

// Confirm confirms a pending reservation, providing a callback URL for settlement notifications.
func (c *Client) Confirm(reservationID uint64, callbackURL string) error {
	return c.doRequest("POST", fmt.Sprintf("/reserve/%d/confirm", reservationID), ConfirmRequest{
		CallbackURL: callbackURL,
	}, nil)
}

// Cancel cancels a pending reservation on the remote exchange.
func (c *Client) Cancel(reservationID uint64) error {
	return c.doRequest("POST", fmt.Sprintf("/reserve/%d/cancel", reservationID), nil, nil)
}

// PlaceOrder places a new order on the remote exchange.
func (c *Client) PlaceOrder(req OrderRequest) (*OrderResponse, error) {
	var r OrderResponse
	err := c.doRequest("POST", "/orders", req, &r)
	return &r, err
}

// PollOrder retrieves the current status of an order on the remote exchange.
func (c *Client) PollOrder(orderID uint64) (*OrderResponse, error) {
	var r OrderResponse
	err := c.doRequest("GET", fmt.Sprintf("/orders/%d", orderID), nil, &r)
	return &r, err
}

// FindOrder returns the order with a client reference, or nil if there is none.
func (c *Client) FindOrder(reference string) (*OrderResponse, error) {
	var orders []OrderResponse
	err := c.doRequest("GET", "/orders?client_reference="+url.QueryEscape(reference), nil, &orders)
	return withReference(orders, reference), err
}

// withReference finds an order in a list. The other system may not know the
// filter and return them all.
func withReference(orders []OrderResponse, reference string) *OrderResponse {
	for i := range orders {
		if orders[i].ClientReference == reference {
			return &orders[i]
		}
	}
	return nil
}

// CancelOrder cancels an active order on the remote exchange.
func (c *Client) CancelOrder(orderID uint64) error {
	return c.doRequest("DELETE", fmt.Sprintf("/orders/%d", orderID), nil, nil)
}

// SendPayment sends a payment notification to the counterparty exchange.
func (c *Client) SendPayment(req ReceivePaymentRequest) error {
	return c.doRequest("POST", "/receive-payment", req, nil)
}

// DeliverStock sends a stock delivery notification to the counterparty exchange.
func (c *Client) DeliverStock(req ReceiveStockRequest) error {
	return c.doRequest("POST", "/receive-stock", req, nil)
}

// SendFillWebhook tells the owner of an order about a fill.
func (c *Client) SendFillWebhook(webhook OrderFillWebhook) error {
	return c.doRequest("POST", "/webhook/order-fill", webhook, nil)
}
