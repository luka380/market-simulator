package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// maxResponseBytes limits what is read from another system.
const maxResponseBytes = 10 << 20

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
	url := c.baseURL + path
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reqBody = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, reqBody)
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
			return fmt.Errorf("%s: %s", errResp.Error.Code, errResp.Error.Message)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(respBody))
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

// SendFillWebhook fires an order-fill webhook to the counterparty (best-effort, errors are ignored).
func (c *Client) SendFillWebhook(webhook OrderFillWebhook) {
	_ = c.doRequest("POST", "/webhook/order-fill", webhook, nil)
}
