# Decentralized Exchange Protocol (DEP) Specification

## 1. Overview

The Decentralized Exchange Protocol (DEP) enables inter-exchange trading between independent market simulator instances. This simulator is a **provider**: it exposes its order book to external clients. It does not trade on other exchanges itself.

### Roles

- **Provider:** An exchange that exposes its order book, listings, and trading endpoints via the DEP protocol. Any registered exchange in the system can serve as a provider.
- **Client:** A system (a bank or another exchange) that connects to a provider to discover stocks, place orders, and execute trades.

### Base Path

All protocol endpoints are scoped under:

```
/exchanges/:exchange_id/protocol/...
```

Where `exchange_id` identifies the specific simulated exchange on the provider.

---

## 2. Authentication

All protocol requests must include the client's API key in the `X-Protocol-Key` header (`X-API-Key` works too):

```
X-Protocol-Key: ms_<64_hex_characters>
```

**Obtaining a key:** the operator registers each client once with `POST /api/banks/register` (needs `X-Admin-Key`) and passes on the key from the response. It is not shown again.

There is a second kind of key, `dep_` followed by 64 hex characters. A bank that runs an exchange of its own registers it with `POST /api/exchanges/register-external` and receives such a key. The simulator sends it as `X-Protocol-Key` when it calls that bank, so the bank can recognise the simulator. It does not give access to this API.

Requests without a valid key receive `401 Unauthorized`.

---

## 3. Protocol Endpoints

### 3.1 Market Data (Read-Only)

#### List Stocks

```
GET /exchanges/:exchange_id/protocol/stocks
```

Returns all stocks listed on this exchange.

| Parameter          | Type   | In    | Description                                              |
|--------------------|--------|-------|----------------------------------------------------------|
| `sector`           | string | query | Filter by sector                                         |
| `page`, `per_page` | int    | query | If one is given, returns that page and adds `pagination` |

**Response:**
```json
{
  "data": [
    {
      "ticker": "AAPL",
      "name": "Apple Inc.",
      "sector": "Technology",
      "price": "175.50",
      "high": "178.00",
      "low": "174.25",
      "volume": 52340000,
      "change": "1.25"
    }
  ]
}
```

#### Get Stock by Ticker

```
GET /exchanges/:exchange_id/protocol/stocks/:ticker
```

Returns a single stock's current data.

#### List Listings

```
GET /exchanges/:exchange_id/protocol/listings
```

Returns all listings on the exchange, optionally filtered.

| Parameter       | Type   | In    | Description                           |
|-----------------|--------|-------|---------------------------------------|
| `security_type` | string | query | Filter: stock, futures, forex, option |

**Response:**
```json
{
  "data": [
    {
      "listing_id": 1,
      "ticker": "AAPL",
      "security_type": "stock",
      "price": "175.50",
      "high": "178.00",
      "low": "174.25",
      "volume": 52340000,
      "change": "1.25"
    }
  ]
}
```

#### Get Order Book

```
GET /exchanges/:exchange_id/protocol/listings/:listing_id/orderbook
```

Returns aggregated bid/ask levels for a listing, best price first.

| Parameter | Type | In    | Description                              | Default |
|-----------|------|-------|------------------------------------------|---------|
| `depth`   | int  | query | Price levels per side, at most 100       | 20      |

`market_price` is the middle between the best bid and the best ask, and `spread` their distance. If one side is empty, `market_price` is the last price and `spread` is `0`.

**Response:**
```json
{
  "data": {
    "listing_id": 1,
    "ticker": "AAPL",
    "market_price": "175.45",
    "spread": "0.1",
    "bids": [
      { "price": "175.40", "total_quantity": 500 }
    ],
    "asks": [
      { "price": "175.50", "total_quantity": 300 }
    ]
  }
}
```

#### Get Candle History

```
GET /exchanges/:exchange_id/protocol/listings/:listing_id/history
```

| Parameter  | Type   | In    | Description                          | Default     |
|------------|--------|-------|--------------------------------------|-------------|
| `interval` | string | query | Candle interval: 1m, 5m, 15m, 1h, 4h, 1d | 1h    |
| `from`     | string | query | Start time (RFC3339)                 | 30 days ago |
| `to`       | string | query | End time (RFC3339)                   | now         |

**Response:**
```json
{
  "data": [
    {
      "open": 174.0,
      "high": 178.0,
      "low": 173.5,
      "close": 175.5,
      "volume": 52340000,
      "timestamp": "2026-01-15T14:00:00Z"
    }
  ]
}
```

---

### 3.2 Reservation Trading (Two-Phase)

The reservation flow is a two-phase commit: **reserve** then **confirm** (or **cancel**).

#### Create Reservation

```
POST /exchanges/:exchange_id/protocol/reserve
```

Atomically matches against the order book and temporarily locks the matched entries.

**Request Body:**
```json
{
  "ticker": "AAPL",
  "direction": "buy",
  "quantity": 100
}
```

| Field       | Type   | Required | Description                |
|-------------|--------|----------|----------------------------|
| `ticker`    | string | yes      | Stock ticker               |
| `direction` | string | yes      | `buy` or `sell`            |
| `quantity`  | int    | yes      | Number of units (positive) |

**Response:**
```json
{
  "data": {
    "reservation_id": 1,
    "direction": "buy",
    "ticker": "AAPL",
    "listing_id": 1,
    "quantity": 100,
    "price": "175.50",
    "total_cost": "17550.00",
    "expires_at": "2026-01-15T10:05:00Z",
    "matches": [
      { "price": "175.50", "quantity": 100 }
    ]
  }
}
```

`price` is the average price per unit, `total_cost` the exact amount to pay. If the book does not hold enough units, the answer is `409` with the code `insufficient_quantity` and nothing is reserved.

Reservations expire automatically after the configured TTL (`RESERVATION_TTL_SECONDS`, default 30 seconds). Expired reservations release all locked order book entries.

#### Get Reservation

```
GET /exchanges/:exchange_id/protocol/reserve/:id
```

**Response:**
```json
{
  "data": {
    "reservation": {
      "id": 1,
      "bank_id": 1,
      "listing_id": 1,
      "direction": "buy",
      "total_quantity": 100,
      "total_price": "17550.00",
      "status": "pending",
      "expires_at": "2026-01-15T10:05:00Z",
      "created_at": "2026-01-15T10:00:00Z"
    },
    "matches": [
      { "entry_id": 42, "price": "175.50", "quantity": 100 }
    ]
  }
}
```

`status` is one of:

| Status      | Meaning                                                                                  |
|-------------|------------------------------------------------------------------------------------------|
| `pending`   | Reserved until `expires_at`, waiting for confirm or cancel                               |
| `settling`  | Confirmed by the client; the settlement has to end before `expires_at`, which was moved  |
| `confirmed` | The settlement is complete and the trades are made                                       |
| `cancelled` | Cancelled by the client, or the settlement failed; the orders are released               |
| `expired`   | Not confirmed in time; the orders are released                                           |

#### Confirm Reservation

```
POST /exchanges/:exchange_id/protocol/reserve/:id/confirm
```

Starts the settlement (section 4). The orders stay reserved for the client and the trades are made when the settlement is complete. A confirmed reservation cannot be cancelled any more.

**Request Body:**
```json
{
  "callback_url": "https://my-exchange.example.com/protocol"
}
```

`callback_url` must be a public `http` or `https` address. The simulator refuses to connect to loopback, private, link-local and cloud metadata addresses, also when a name resolves to one. `ALLOW_PRIVATE_CALLBACKS=true` permits loopback and private addresses for local development. Redirects are not followed and a call is given up after 10 seconds.

**Response:**
```json
{
  "data": {
    "status": "confirmed",
    "settlement": "in_progress"
  }
}
```

#### Cancel Reservation

```
POST /exchanges/:exchange_id/protocol/reserve/:id/cancel
```

Releases all locked order book entries back to active status.

**Response:**
```json
{
  "data": {
    "status": "cancelled"
  }
}
```

---

### 3.3 Order-Based Trading

For long-lived orders that participate in the order book.

#### Place Order

```
POST /exchanges/:exchange_id/protocol/orders
```

**Request Body:**
```json
{
  "ticker": "AAPL",
  "direction": "buy",
  "order_type": "limit",
  "quantity": 50,
  "limit_value": "175.00",
  "stop_value": null,
  "all_or_none": false,
  "callback_url": "https://my-exchange.example.com/protocol"
}
```

| Field          | Type    | Required                         | Description                              |
|----------------|---------|----------------------------------|------------------------------------------|
| `ticker`       | string  | yes                              | Stock ticker                             |
| `direction`    | string  | yes                              | `buy` or `sell`                          |
| `order_type`   | string  | yes                              | `market`, `limit`, `stop`, `stop_limit`  |
| `quantity`     | int     | yes                              | Number of units (positive)               |
| `limit_value`  | decimal | yes for `limit`, `stop_limit`    | Limit price                              |
| `stop_value`   | decimal | yes for `stop`, `stop_limit`     | Stop trigger price                       |
| `all_or_none`  | bool    | no                               | Fill entirely or not at all              |
| `callback_url` | string  | no                               | Called for every fill, see [Order Fill Webhook](#order-fill-webhook). The rules for `callback_url` in section 3.2 apply |

**Response:** `201 Created`
```json
{
  "data": {
    "order_id": 1,
    "status": "active",
    "direction": "buy",
    "order_type": "limit",
    "ticker": "AAPL",
    "listing_id": 1,
    "quantity": 50,
    "filled_quantity": 0,
    "remaining_quantity": 50,
    "limit_value": "175.00",
    "fills": [],
    "total_filled_cost": "0.00"
  }
}
```

#### Get Order

```
GET /exchanges/:exchange_id/protocol/orders/:id
```

Returns current order status and fill history. Finished orders and reservations are deleted after `RETENTION_DAYS` (30 by default); after that the answer is `404`.

#### Cancel Order

```
DELETE /exchanges/:exchange_id/protocol/orders/:id
```

Cancels what is not filled yet. Earlier fills stay valid.

**Response:**
```json
{
  "data": {
    "status": "cancelled",
    "filled_quantity": 20,
    "remaining_cancelled": 30
  }
}
```

---

### 3.4 Settlement Callbacks

These endpoints are called by the provider on the client. Their paths follow the `callback_url`: with `https://my-exchange.example.com/protocol` the stock arrives at `https://my-exchange.example.com/protocol/receive-stock`.

#### Receive Stock Delivery

```
POST /protocol/receive-stock
```

Called by the provider to deliver stock to the buyer.

**Request Body:**
```json
{
  "reservation_id": 1,
  "order_id": null,
  "ticker": "AAPL",
  "quantity": 100,
  "price": "175.50",
  "total_cost": "17550.00",
  "type": "delivery"
}
```

`type` is either `delivery` (normal) or `reversal` (compensation).

**Response:**
```json
{
  "data": {
    "status": "accepted"
  }
}
```

#### Receive Payment

```
POST /protocol/receive-payment
```

Called by the provider to send payment to the seller.

**Request Body:**
```json
{
  "reservation_id": 1,
  "order_id": null,
  "amount": "17550.00",
  "currency": "USD",
  "type": "payment"
}
```

`type` is either `payment` (normal) or `reversal` (compensation).

**Response:**
```json
{
  "data": {
    "status": "accepted"
  }
}
```

#### Order Fill Webhook

```
POST /protocol/webhook/order-fill
```

Called by the provider for every fill of an order that was placed with a `callback_url`. `filled_quantity`, `remaining_quantity` and `order_status` (`partial` or `filled`) describe the order right after this fill. The calls for one bank arrive one after another, in the order of the fills. The first can arrive before the answer to the request that placed the order.

A call that fails is not repeated, and calls are dropped if more than 1000 wait for the same bank. `GET /orders/:id` always shows all fills.

**Request Body:**
```json
{
  "order_id": 1,
  "fill": {
    "price": "175.50",
    "quantity": 10,
    "total_cost": "1755.00",
    "filled_at": "2026-01-15T14:30:00Z"
  },
  "order_status": "partial",
  "filled_quantity": 10,
  "remaining_quantity": 40
}
```

---

## 4. Settlement Saga

When a client confirms a reservation, the provider exchanges stock and payment with it. Until that is complete the reserved orders stay locked and no trade is made, so there is nothing to take back from the other side of the market if it fails.

### Buy Settlement Flow

1. Client confirms reservation on provider
2. Provider creates a settlement record (`status: confirming`)
3. Provider delivers stock to client via `POST /protocol/receive-stock` (`type: delivery`)
4. Settlement moves to `stock_delivered`
5. Client sends payment to provider via `POST /protocol/receive-payment` (`type: payment`)
6. The trades are made and the settlement moves to `settled`

### Sell Settlement Flow

1. Client confirms sell reservation on provider
2. Provider sends payment to client via `POST /protocol/receive-payment` (`type: payment`)
3. The trades are made and the settlement moves to `settled`

### Failures

A settlement fails if the client cannot be reached, answers with an error, or, when it buys, does not pay within `SETTLEMENT_TIMEOUT_SECONDS` (60 by default) of its confirmation. Then, in one step and only once:

- the settlement moves to `settlement_failed` and the reservation to `cancelled`
- the reserved orders return to the book with the cash or units that were locked behind them; no trade is recorded

A payment that arrives later is answered with `payment_rejected`.

The provider then sends the message of the delivery again with `type: reversal`. The client must take back the stock, or return the money, that it booked for this `reservation_id`, and ignore the message if it booked nothing or has already handled it.

The reversal is repeated until the client accepts it, over REST with a `2xx` answer and over WebSocket as described in section 7.7. The pause between two attempts starts at 15 seconds and doubles up to one hour. After 20 attempts, about 12 hours, the provider gives up. Attempts continue after a restart. An answer can get lost, so **the same reversal can arrive more than once**; `reservation_id` identifies it. The provider restores its own books once, whatever happens to the message.

Orders placed with `POST /orders` do not start a settlement; their fills are reported by the order itself, by `order_fill` events and to the `callback_url` of the order.

### Settlement States

| Status              | Description                                     |
|---------------------|-------------------------------------------------|
| `confirming`        | Settlement created, stock or payment is being sent |
| `stock_delivered`   | Stock delivered, awaiting payment               |
| `settled`           | Both sides fulfilled, trades made               |
| `settlement_failed` | Failed or not paid in time; everything released |

---

## 5. Error Codes

All errors follow the standard envelope:

```json
{
  "error": {
    "code": "error_code",
    "message": "Human-readable description"
  }
}
```

| Code                | HTTP Status | Description                                    |
|---------------------|-------------|------------------------------------------------|
| `validation_error`  | 400         | Invalid request parameters                     |
| `not_found`         | 404         | Stock, listing, order, or reservation not found |
| `reserve_failed`    | 400         | Reservation could not be created               |
| `insufficient_quantity` | 409     | The order book does not hold enough units to reserve |
| `reservation_expired` | 410       | The reservation was not confirmed in time      |
| `confirm_failed`    | 400         | Reservation could not be confirmed             |
| `payment_rejected`  | 400         | Wrong amount, or no payment is due (any more)  |
| `cancel_failed`     | 400         | Reservation or order could not be cancelled    |
| `order_failed`      | 400         | Order could not be placed                      |
| `unauthorized`      | 401         | Missing or invalid X-Protocol-Key              |
| `rate_limited`      | 429         | Too many requests; wait as long as `Retry-After` says |
| `internal_error`    | 500         | Server-side error                              |

---

## 6. Example Flows

### Example 1: Buy Stock via Reservation

A client (Bank B) wants to buy 50 shares of AAPL on Exchange 1.

```
1. GET  /exchanges/1/protocol/stocks
   <- List of available stocks with prices

2. POST /exchanges/1/protocol/reserve
   -> { "ticker": "AAPL", "direction": "buy", "quantity": 50 }
   <- { "reservation_id": 7, "total_cost": "8775.00", "expires_at": "..." }

3. POST /exchanges/1/protocol/reserve/7/confirm
   -> { "callback_url": "https://bank-b.example.com/protocol" }
   <- { "status": "confirmed", "settlement": "in_progress" }

4. Provider calls POST https://bank-b.example.com/protocol/receive-stock
   -> { "reservation_id": 7, "ticker": "AAPL", "quantity": 50, "price": "175.50", "total_cost": "8775.00", "type": "delivery" }

5. Bank B calls POST /exchanges/1/protocol/receive-payment
   -> { "reservation_id": 7, "amount": "8775.00", "currency": "USD", "type": "payment" }
```

### Example 2: Place a Limit Order

A client wants to place a standing buy order that stays on the book.

```
1. POST /exchanges/1/protocol/orders
   -> {
        "ticker": "AAPL",
        "direction": "buy",
        "order_type": "limit",
        "quantity": 100,
        "limit_value": "170.00",
        "callback_url": "https://bank-b.example.com/protocol"
      }
   <- { "order_id": 12, "status": "active", "filled_quantity": 0 }

2. GET /exchanges/1/protocol/orders/12
   <- { "order_id": 12, "status": "active", "filled_quantity": 0 }

   (Each fill is sent to https://bank-b.example.com/protocol/webhook/order-fill
    and appears here and as an order_fill event over WebSocket)

3. DELETE /exchanges/1/protocol/orders/12
   <- { "status": "cancelled", "filled_quantity": 0, "remaining_cancelled": 100 }
```

### Example 3: Cancel a Reservation

If the client decides not to proceed after reserving:

```
1. POST /exchanges/1/protocol/reserve
   -> { "ticker": "AAPL", "direction": "buy", "quantity": 50 }
   <- { "reservation_id": 8, ... }

2. POST /exchanges/1/protocol/reserve/8/cancel
   <- { "status": "cancelled" }
```

All locked order book entries are released back to the active pool.

---

## 7. WebSocket Transport

The DEP protocol supports WebSocket as an alternative to the REST transport. All methods and events are available over a single persistent connection, making it suitable for real-time trading and low-latency order management.

### 7.1 Connection

```
ws://host/exchanges/:exchange_id/protocol/ws
```

Where `:exchange_id` is the ID of the simulated exchange to connect to.

### 7.2 Authentication

The **first message** sent after connecting must be an `authenticate` request. All subsequent messages before authentication is confirmed are rejected with `{"error": {"code": "unauthorized", ...}}`.

```json
{"id": 1, "method": "authenticate", "params": {"protocol_key": "ms_<64_hex_characters>"}}
```

On success the server responds:

```json
{"id": 1, "result": {"status": "authenticated", "bank_id": 3}}
```

### 7.3 Message Format

There are three message types on the wire:

**Request** (client → server)

| Field    | Type            | Description                                  |
|----------|-----------------|----------------------------------------------|
| `id`     | uint64          | Caller-supplied correlation ID               |
| `method` | string          | Method name (see table below)                |
| `params` | object (JSON)   | Method-specific parameters (may be omitted)  |

```json
{"id": 42, "method": "get_stock", "params": {"ticker": "APXT"}}
```

**Response** (server → client, in reply to a request)

| Field    | Type   | Description                            |
|----------|--------|----------------------------------------|
| `id`     | uint64 | Echoes the request `id`                |
| `result` | any    | Present on success                     |
| `error`  | object | Present on failure: `{code, message}`  |

```json
{"id": 42, "result": {"ticker": "APXT", "price": "52.30", ...}}
```

**Event** (server → client, unsolicited push)

| Field   | Type   | Description                               |
|---------|--------|-------------------------------------------|
| `event` | string | Event type name (see table below)         |
| `data`  | any    | Event-specific payload                    |

```json
{"event": "price_update", "data": {"ticker": "APXT", "price": "52.45"}}
```

### 7.4 Methods

| Method                 | Direction | Params                                                                                    | Description                                      |
|------------------------|-----------|-------------------------------------------------------------------------------------------|--------------------------------------------------|
| `authenticate`         | C → S     | `protocol_key`                                                                            | Authenticate the connection (must be first)      |
| `subscribe`            | C → S     | `channels[]`, `tickers[]`                                                                 | Subscribe to market-data events for tickers      |
| `unsubscribe`          | C → S     | `channels[]`, `tickers[]`                                                                 | Remove subscriptions                             |
| `list_stocks`          | C → S     | `sector` _(optional)_                                                                     | List all stocks on this exchange                 |
| `get_stock`            | C → S     | `ticker`                                                                                  | Get a single stock's current data                |
| `list_listings`        | C → S     | `security_type` _(optional)_                                                              | List all listings, optionally filtered by type   |
| `get_orderbook`        | C → S     | `listing_id`, `depth` _(default 20, at most 100)_                                                | Get aggregated bid/ask levels                    |
| `get_history`          | C → S     | `listing_id`, `interval`, `from` (RFC3339), `to` (RFC3339)                               | Get OHLCV candle history                         |
| `reserve`              | C → S     | `ticker`, `direction`, `quantity`                                                         | Two-phase: atomically reserve order-book entries |
| `get_reservation`      | C → S     | `reservation_id`                                                                          | Retrieve reservation status and matches          |
| `confirm_reservation`  | C → S     | `reservation_id`, `callback_url` _(optional)_                                             | Commit a pending reservation; triggers settlement|
| `cancel_reservation`   | C → S     | `reservation_id`                                                                          | Release locked entries back to the book          |
| `place_order`          | C → S     | `ticker`, `direction`, `order_type`, `quantity`, `limit_value`, `stop_value`, `all_or_none`, `callback_url` | Place a standing order on the book             |
| `get_order`            | C → S     | `order_id`                                                                                | Get order status and fills                       |
| `cancel_order`         | C → S     | `order_id`                                                                                | Cancel an active order                           |
| `receive_stock`        | C → S     | `ticker`, `quantity`, `price`, `total_cost`, `type`, `reservation_id`, `order_id`        | Accept a stock delivery from the provider        |
| `receive_payment`      | C → S     | `amount`, `currency`, `type`, `reservation_id`, `order_id`                               | Accept a payment from the provider               |

### 7.5 Events

| Event                | Delivery           | Description                                                         |
|----------------------|--------------------|---------------------------------------------------------------------|
| `price_update`       | Subscription       | The price changed, through a trade or because the best offers did; payload: `{listing_id, ticker, price, high, low, volume, change}` |
| `trade`              | Subscription       | A trade was executed; payload: `{listing_id, ticker, price, quantity, executed_at}` |
| `orderbook_update`   | Subscription       | The quantity at one price changed; payload: `{listing_id, ticker, side, price, total_quantity, action}`, see below |
| `order_fill`         | Automatic (bank)   | One of the bank's orders received a partial or full fill; payload as in the [Order Fill Webhook](#order-fill-webhook) |
| `order_status`       | Automatic (bank)   | One of the bank's orders ended; payload: `{order_id, status, filled_quantity, remaining_quantity}` with `status` `filled` or `cancelled` |
| `reservation_expired` | Automatic (bank)  | A reservation was not confirmed in time; payload: `{reservation_id, status}` |
| `settlement_update`  | Automatic (bank)   | A settlement reached the next state of section 4; payload: `{settlement_id, reservation_id, status}` |
| `receive_stock`      | Automatic (bank)   | Provider delivers stock to the buyer during settlement              |
| `receive_payment`    | Automatic (bank)   | Provider delivers payment to the seller during settlement           |

`high`, `low`, `volume` and `change` belong to the trading day, which begins at midnight UTC of the market clock.

`orderbook_update` carries the new total at that price. `side` is `bid` or `ask`; `action` is `add` for a price that was not in the book before, `update`, or `remove` with a `total_quantity` of `0`. Load the book with `get_orderbook` after subscribing and apply the updates to it.

Events are dropped if a client does not read them fast enough. After a gap or a new connection, load the current state again.

### 7.6 Subscription

Use `subscribe` and `unsubscribe` to control which market-data events are delivered:

```json
{"id": 2, "method": "subscribe", "params": {"channels": ["price_update", "trade"], "tickers": ["APXT", "BNKX"]}}
```

- **Subscription-gated events** (`price_update`, `trade`, `orderbook_update`): only sent when the connection has an active subscription for the relevant channel and ticker.
- **Automatic events** (all others): delivered to all authenticated connections belonging to the affected bank — no subscription needed.

To subscribe to all tickers use the wildcard `"*"`:

```json
{"id": 3, "method": "subscribe", "params": {"channels": ["price_update"], "tickers": ["*"]}}
```

### 7.7 Settlement over WebSocket

During the settlement saga the provider attempts to deliver assets by pushing `receive_stock` and `receive_payment` events directly over WebSocket:

```json
{"event": "receive_stock", "data": {"ticker": "APXT", "quantity": 50, "price": "52.30", "total_cost": "2615.00", "type": "delivery", "reservation_id": 7}}
{"event": "receive_payment", "data": {"amount": "2615.00", "currency": "USD", "type": "payment", "reservation_id": 7}}
```

A failed settlement sends the same event again with `"type": "reversal"`. Accept it by calling `receive_stock` or `receive_payment` with the same `type` and `reservation_id`; until then it is repeated:

```json
{"id": 9, "method": "receive_stock", "params": {"ticker": "APXT", "quantity": 50, "type": "reversal", "reservation_id": 7}}
```

If the bank is **not connected** via WebSocket, the provider falls back to the REST callback URL supplied in the `confirm_reservation` params.

### 7.8 Example: Full Trading Flow over WebSocket

```
1. Connect
   Client opens ws://exchange.example.com/exchanges/1/protocol/ws

2. Authenticate
   → {"id": 1, "method": "authenticate", "params": {"protocol_key": "ms_abc123..."}}
   ← {"id": 1, "result": {"status": "authenticated", "bank_id": 7}}

3. Subscribe to price updates
   → {"id": 2, "method": "subscribe", "params": {"channels": ["price_update"], "tickers": ["APXT"]}}
   ← {"id": 2, "result": {"subscribed": ["price_update"], "tickers": ["APXT"]}}

4. Check the order book
   → {"id": 3, "method": "get_orderbook", "params": {"listing_id": 12}}
   ← {"id": 3, "result": {"listing_id": 12, "market_price": "52.30", "bids": [...], "asks": [...]}}

5. Place a limit buy order
   → {"id": 4, "method": "place_order", "params": {"ticker": "APXT", "direction": "buy", "order_type": "limit", "quantity": 10, "limit_value": "52.00"}}
   ← {"id": 4, "result": {"order_id": 88, "status": "active", "filled_quantity": 0, ...}}

6. Receive fill event (server-pushed, no request needed)
   ← {"event": "order_fill", "data": {"order_id": 88, "fill": {"price": "52.00", "quantity": 10, "total_cost": "520.00", "filled_at": "..."}, "order_status": "filled", "filled_quantity": 10, "remaining_quantity": 0}}
```
