# Decentralized Exchange Protocol (DEP) Specification

## 1. Overview

The Decentralized Exchange Protocol (DEP) enables inter-exchange trading between independent market simulator instances. This simulator is a **provider**: it exposes its order books to external clients. It is also a **client**: its simulated agents can trade on the exchanges of banks and other simulators, see [section 8](#8-the-simulator-as-a-client).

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

**Tickers.** Currency pairs are listed with a slash, for example `EUR/USD`. Requests may leave it out: `EURUSD` is the same.

**Limits.** One order or reservation may be for at most 1,000,000 units. Prices are from 0.00000001 to 1,000,000 and are rounded to 8 decimal places. `limit_value` times `quantity` may be at most 1,000,000,000. Anything beyond is answered with `validation_error`, and so is text with a zero byte.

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

Returns aggregated bid/ask levels for a listing, best price first. The best bid is always below the best ask. All-or-none orders are not included, because smaller orders cannot trade with them.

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

`timestamp` is the beginning of a candle. Candles begin at whole intervals of the clock in UTC, for example at every full hour, and the answer contains every candle that overlaps the time from `from` to `to`. Only the candle that is still running changes from one request to the next. Intervals under one hour in which nothing changed can be missing; the price is then the last `close`.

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
| `ticker`    | string | yes      | Ticker of any listing on this exchange: a stock, future, option or currency pair |
| `direction` | string | yes      | `buy` or `sell`            |
| `quantity`  | int    | yes      | Number of units, 1 to 1,000,000 |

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
    ],
    "securities_delta": "+100",
    "cost_delta": "-17550.00"
  }
}
```

The two deltas say what the client's own books change by.

`price` is the average price per unit, `total_cost` the exact amount to pay. If the book does not hold enough units, the answer is `409` with the code `insufficient_quantity` and nothing is reserved.

Reservations expire automatically after the configured TTL (`RESERVATION_TTL_SECONDS`, default 30 seconds). Expired reservations release all locked order book entries. If the answer to this request is lost, simply reserve again.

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
    ],
    "ticker": "AAPL",
    "exchange_name": "NYSE",
    "settlement": { "settlement_id": 12, "status": "stock_delivered", "quantity": 100, "price": "175.50", "total_cost": "17550.00" }
  }
}
```

`settlement` is there once the client has confirmed; its states are described in [section 4](#settlement-states). The `status` of the reservation is one of:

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

Starts the settlement (section 4). The orders stay reserved for the client until it has done its part; then the trades are made. A client that sells delivers its stock after this call. A confirmed reservation cannot be cancelled any more.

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
  "callback_url": "https://my-exchange.example.com/protocol",
  "client_reference": "order-2026-0815"
}
```

| Field          | Type    | Required                         | Description                              |
|----------------|---------|----------------------------------|------------------------------------------|
| `ticker`       | string  | yes                              | Ticker of any listing on this exchange   |
| `direction`    | string  | yes                              | `buy` or `sell`                          |
| `order_type`   | string  | yes                              | `market`, `limit`, `stop`, `stop_limit`  |
| `quantity`     | int     | yes                              | Number of units, 1 to 1,000,000          |
| `limit_value`  | decimal | yes for `limit`, `stop_limit`    | Limit price                              |
| `stop_value`   | decimal | yes for `stop`, `stop_limit`     | Stop trigger price                       |
| `all_or_none`  | bool    | no                               | Fill entirely or not at all              |
| `callback_url` | string  | no                               | If set, every fill is reported there (see [Order Fill Webhook](#order-fill-webhook)) and settled (see section 4). The rules for `callback_url` in section 3.2 apply |
| `client_reference` | string | no                            | Your own name for the order, at most 64 characters, see below |

**Sending an order again.** If the answer to an order is lost, you cannot know whether it was placed. With a `client_reference` you can send the same request again: a bank has only one order with a reference, on all exchanges together. If it exists, it is returned in its present state with `200 OK` instead of `201 Created`. If the reference belongs to an order with other values, the answer is `409` with the code `reference_conflict`. A request that was refused does not use up its reference. A reference is free again when its order is deleted, see [Get Order](#get-order).

**Response:** `201 Created`
```json
{
  "data": {
    "order_id": 1,
    "client_reference": "order-2026-0815",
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
    "total_filled_cost": "0.00",
    "securities_delta": "+0",
    "cost_delta": "-0.00"
  }
}
```

#### List Orders

```
GET /exchanges/:exchange_id/protocol/orders
```

Returns the client's own orders on this exchange, newest first, each in the form of the answer above, and `pagination` with `page`, `per_page` and `total`.

| Parameter          | Type   | In    | Description                                     | Default |
|--------------------|--------|-------|-------------------------------------------------|---------|
| `status`           | string | query | `active`, `partial`, `filled` or `cancelled`    | all     |
| `client_reference` | string | query | The order with this reference                   | all     |
| `page`, `per_page` | int    | query | Which page, and orders per page (at most 500)   | 1, 20   |

#### Get Order

```
GET /exchanges/:exchange_id/protocol/orders/:id
```

Returns current order status and fill history in the form of the answer above. An order with a `callback_url` also has a list `settlements` with one entry for each fill: `{settlement_id, status, quantity, price, total_cost}`. Finished orders and reservations are deleted after `RETENTION_DAYS` (30 by default); after that the answer is `404`.

#### Cancel Order

```
DELETE /exchanges/:exchange_id/protocol/orders/:id
```

Cancels what is not filled yet. Earlier fills stay, and their settlements go on.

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

### 3.4 Settlement Messages

Stock and money change hands in two messages. "Stock" stands for the units of any security here. The messages are the same in both directions: the provider sends them to the `callback_url` of the client, and the client sends them to the provider. With the `callback_url` `https://my-exchange.example.com/protocol`, the stock arrives at `https://my-exchange.example.com/protocol/receive-stock`.

Every message names the `reservation_id` or `order_id` it belongs to. An order can have several fills, and each is settled on its own. The provider numbers them with `settlement_id`. A client that answers for an order should repeat that number; without it, the oldest open settlement of the order with a matching amount is meant.

#### Receive Stock

```
POST {callback_url}/receive-stock                        provider → client: stock that the client bought
POST /exchanges/:exchange_id/protocol/receive-stock      client → provider: stock that the client sells
```

**Request Body:**
```json
{
  "reservation_id": 1,
  "order_id": null,
  "settlement_id": 12,
  "ticker": "AAPL",
  "quantity": 100,
  "price": "175.50",
  "total_cost": "17550.00",
  "type": "delivery"
}
```

`type` is `delivery` or `reversal`. A reversal takes a delivery back, see [Failures](#failures).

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
POST {callback_url}/receive-payment                      provider → client: money for stock that the client sold
POST /exchanges/:exchange_id/protocol/receive-payment    client → provider: money for stock that the client bought
```

**Request Body:**
```json
{
  "reservation_id": 1,
  "order_id": null,
  "settlement_id": 12,
  "amount": "17550.00",
  "currency": "USD",
  "type": "payment"
}
```

`type` is `payment` or `reversal`. The answer is the same as for stock. The provider accepts only the exact quantity or amount that is due.

#### Order Fill Webhook

```
POST {callback_url}/webhook/order-fill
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

A settlement exchanges stock and money with a client. It belongs to a confirmed reservation or to one fill of an order that was placed with a `callback_url`. The client has `SETTLEMENT_TIMEOUT_SECONDS` (60 by default) to do its part.

Orders without a `callback_url` are not settled. The provider only records their fills.

### Reservations

The reserved orders stay locked and nothing is traded until the client has done its part.

| Step | The client buys                                                | The client sells                                               |
|------|----------------------------------------------------------------|----------------------------------------------------------------|
| 1    | It confirms; the settlement is `confirming`                    | It confirms; the settlement is `confirming`                    |
| 2    | The provider delivers the stock: `stock_delivered`             | The client delivers the stock: `stock_received`                |
| 3    | The client pays; the trades are made                           | The provider pays; the trades are made                         |
| 4    | `settled`, and the reservation is `confirmed`                  | `settled`, and the reservation is `confirmed`                  |

### Orders

An order trades at once when it meets another one. The settlement follows, and until it ends simulated agents cannot use what they received.

| Step | A buy order is filled                                          | A sell order is filled                                         |
|------|----------------------------------------------------------------|----------------------------------------------------------------|
| 1    | The provider delivers the stock: `stock_delivered`             | The provider pays: `payment_sent`                              |
| 2    | The client pays: `settled`                                     | The client delivers the stock: `settled`                       |

### Trades with a client on both sides

If the other side of a trade is settled too, both settlements succeed or fail together. A client that has done its part first sees `payment_received` or `stock_received` until the other one has done its part as well. The same is true for all fills of an all-or-none order.

### Failures

A settlement fails if the client cannot be reached, answers with an error, or does not do its part in time. Then, in one step and only once:

- the settlement moves to `settlement_failed`
- a reservation moves to `cancelled`, and the reserved orders return to the book with the cash or units that were locked behind them
- a trade that was made already is undone by a compensating trade. The orders lose the fill, which `GET /orders/:id` shows as a second fill with a negative quantity. An order of a client that failed is `cancelled`. An order of anyone else returns to the book, and its owner gets an `order_status` event. Compensating trades change neither the price nor the volume of the listing, and there is no `trade` event for them

An order that returns to the book, after a failed settlement or because a reservation was cancelled or has expired, is matched again at once. If a fitting order arrived in the meantime, it can be filled immediately, with a new fill and, if it has a `callback_url`, a new settlement.

What a client sends later is answered with `settlement_failed`.

The provider then sends its message to the client again with `type: reversal`. This also goes to a client that did its part if the trade failed because of the other side. The client must take back what it booked for this `reservation_id` or `settlement_id`: it gives up what it received and has again what it sent. It ignores the message if it booked nothing or has already handled it.

The reversal is repeated until the client accepts it, over REST with a `2xx` answer and over WebSocket as described in section 7.7. The pause between two attempts starts at 15 seconds and doubles up to one hour. After 20 attempts, about 12 hours, the provider gives up. Attempts continue after a restart. An answer can get lost, so **the same reversal can arrive more than once**. The provider restores its own books once, whatever happens to the message.

### Settlement States

| Status              | Description                                                            |
|---------------------|------------------------------------------------------------------------|
| `confirming`        | The settlement has begun, nothing has changed hands                    |
| `stock_delivered`   | The client has the stock and has to pay                                |
| `payment_sent`      | The client has the money for its filled sell order and has to deliver  |
| `payment_received`  | The client has paid; the other side of the trade is not finished       |
| `stock_received`    | The client has delivered; it is being paid, or the other side of the trade is not finished |
| `settled`           | Both sides have what they traded                                       |
| `settlement_failed` | Failed or not completed in time; everything is undone                  |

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
| `payment_rejected`  | 400         | Wrong amount, or no payment is due             |
| `delivery_rejected` | 400         | Wrong ticker or quantity, or no delivery is due |
| `settlement_failed` | 502         | The settlement has failed and was undone       |
| `cancel_failed`     | 400         | Reservation or order could not be cancelled    |
| `order_failed`      | 400         | Order could not be placed                      |
| `reference_conflict` | 409        | The `client_reference` belongs to another order |
| `unauthorized`      | 401         | Missing or invalid X-Protocol-Key              |
| `rate_limited`      | 429         | Too many requests; wait as long as `Retry-After` says |
| `internal_error`    | 500         | Server-side error                              |
| `parse_error`, `unknown_method` | WebSocket only | Not valid JSON, or no such method |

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
   -> { "reservation_id": 7, "settlement_id": 3, "ticker": "AAPL", "quantity": 50, "price": "175.50", "total_cost": "8775.00", "type": "delivery" }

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
   <- { "order_id": 12, "status": "partial", "filled_quantity": 40 }

   (Each fill is sent to https://bank-b.example.com/protocol/webhook/order-fill
    and appears here and as an order_fill event over WebSocket.
    The provider also delivers its stock, which Bank B has to pay for:)
   <- POST https://bank-b.example.com/protocol/receive-stock
      { "order_id": 12, "settlement_id": 4, "ticker": "AAPL", "quantity": 40, "price": "170.00", "total_cost": "6800.00", "type": "delivery" }
   -> POST /exchanges/1/protocol/receive-payment
      { "order_id": 12, "settlement_id": 4, "amount": "6800.00", "currency": "USD", "type": "payment" }

3. DELETE /exchanges/1/protocol/orders/12
   <- { "status": "cancelled", "filled_quantity": 40, "remaining_cancelled": 60 }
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

The **first message** sent after connecting must be an `authenticate` request. All subsequent messages before authentication is confirmed are rejected with `{"error": {"code": "unauthorized", ...}}`. A wrong key gets the same error, and then the connection is closed.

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
| `list_stocks`          | C → S     | `sector`, `page`, `per_page` _(all optional)_                                             | List all stocks on this exchange                 |
| `get_stock`            | C → S     | `ticker`                                                                                  | Get a single stock's current data                |
| `list_listings`        | C → S     | `security_type` _(optional)_                                                              | List all listings, optionally filtered by type   |
| `get_orderbook`        | C → S     | `listing_id`, `depth` _(default 20, at most 100)_                                                | Get aggregated bid/ask levels                    |
| `get_history`          | C → S     | `listing_id`, `interval`, `from` (RFC3339), `to` (RFC3339)                               | Get OHLCV candle history                         |
| `reserve`              | C → S     | `ticker`, `direction`, `quantity`                                                         | Two-phase: atomically reserve order-book entries |
| `get_reservation`      | C → S     | `reservation_id`                                                                          | Retrieve reservation status and matches          |
| `confirm_reservation`  | C → S     | `reservation_id`, `callback_url` _(optional)_                                             | Commit a pending reservation; triggers settlement|
| `cancel_reservation`   | C → S     | `reservation_id`                                                                          | Release locked entries back to the book          |
| `place_order`          | C → S     | `ticker`, `direction`, `order_type`, `quantity`, `limit_value`, `stop_value`, `all_or_none`, `callback_url`, `client_reference` | Place a standing order on the book             |
| `list_orders`          | C → S     | `status`, `client_reference`, `page`, `per_page` _(all optional)_                         | List the bank's own orders, newest first        |
| `get_order`            | C → S     | `order_id`                                                                                | Get order status and fills                       |
| `cancel_order`         | C → S     | `order_id`                                                                                | Cancel an active order                           |
| `receive_stock`        | C → S     | as in [Receive Stock](#receive-stock)                                                     | Deliver stock that the client sells, or accept a reversal |
| `receive_payment`      | C → S     | as in [Receive Payment](#receive-payment)                                                 | Pay for stock that the client bought, or accept a reversal |

### 7.5 Events

| Event                | Delivery           | Description                                                         |
|----------------------|--------------------|---------------------------------------------------------------------|
| `price_update`       | Subscription       | The price changed, through a trade or because the best offers did; payload: `{listing_id, ticker, price, high, low, volume, change}` |
| `trade`              | Subscription       | A trade was executed; payload: `{listing_id, ticker, price, quantity, executed_at}` |
| `orderbook_update`   | Subscription       | The quantity at one price changed; payload: `{listing_id, ticker, side, price, total_quantity, action}`, see below |
| `order_fill`         | Automatic (bank)   | One of the bank's orders received a partial or full fill; payload as in the [Order Fill Webhook](#order-fill-webhook) |
| `order_status`       | Automatic (bank)   | One of the bank's orders ended or lost a fill whose settlement failed; payload: `{order_id, status, filled_quantity, remaining_quantity}` |
| `reservation_expired` | Automatic (bank)  | A reservation was not confirmed in time; payload: `{reservation_id, status}` |
| `settlement_update`  | Automatic (bank)   | A settlement reached the next state of section 4; payload: `{settlement_id, reservation_id, order_id, status}` |
| `receive_stock`      | Automatic (bank)   | The provider delivers stock to the buyer, or takes it back           |
| `receive_payment`    | Automatic (bank)   | The provider pays the seller, or takes the money back                |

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

Both lists are required. Any other channel is answered with `validation_error`, and a ticker that is not traded on this exchange with `not_found`; then nothing is subscribed.

To subscribe to all tickers use the wildcard `"*"`:

```json
{"id": 3, "method": "subscribe", "params": {"channels": ["price_update"], "tickers": ["*"]}}
```

### 7.7 Settlement over WebSocket

While the bank is connected, the provider sends the messages of section 3.4 as events:

```json
{"event": "receive_stock", "data": {"reservation_id": 7, "order_id": null, "settlement_id": 3, "ticker": "APXT", "quantity": 50, "price": "52.30", "total_cost": "2615.00", "type": "delivery"}}
{"event": "receive_payment", "data": {"reservation_id": 8, "order_id": null, "settlement_id": 4, "amount": "2615.00", "currency": "USD", "type": "payment"}}
```

The client does its part with the method of the same name:

```json
{"id": 8, "method": "receive_payment", "params": {"reservation_id": 7, "settlement_id": 3, "amount": "2615.00", "currency": "USD", "type": "payment"}}
```

A failed settlement sends its event again with `"type": "reversal"`. Accept it by calling the method with the same `type` and IDs; until then it is repeated:

```json
{"id": 9, "method": "receive_stock", "params": {"reservation_id": 7, "settlement_id": 3, "ticker": "APXT", "quantity": 50, "type": "reversal"}}
```

If the bank is **not connected** via WebSocket, the provider calls the `callback_url` of the reservation or order instead.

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

---

## 8. The Simulator as a Client

The operator can let simulated agents trade on external exchanges with `POST /api/admin/agent-external-trading`, separately for buying and selling. The exchanges come from `POST /api/exchanges/register-external` and `POST /api/admin/exchanges/add-external`. An external exchange has to offer the endpoints of section 3 below its `base_url`, or the methods of section 7 at its `websocket_url`. If both are given, the WebSocket is preferred and REST is used while it cannot be reached.

In every tick about 5 % of the agents visit one of the exchanges. Each loads the stocks and decides with the strategy of its archetype. A market order becomes a reservation that the agent confirms at once, unless the price is more than 5 % worse than the listed one. A limit order is placed with `POST /orders` and a `client_reference`, and cancelled after `AGENT_ORDER_TTL_SECONDS`.

The agent's cash, or the units it sells, stay locked until the exchange reports that the settlement is complete. Agents sell on an external exchange only what they bought there. If an answer is lost, the simulator asks for the state of the reservation or order before it repeats anything, also after a restart. An order without an answer is searched with `GET /orders?client_reference=...` after a minute; if it is not there, the lock is released. If an exchange does not answer for 24 hours, the trade is given up and the lock released.

### Callback addresses

For each reservation and order the simulator chooses a new `callback_url` below its `SELF_BASE_URL`, which the other exchange has to be able to reach:

```
{SELF_BASE_URL}/protocol/{token}/receive-stock
{SELF_BASE_URL}/protocol/{token}/receive-payment
{SELF_BASE_URL}/protocol/{token}/webhook/order-fill
```

The token is a random secret. It proves that the caller is the exchange that was told the address, so no other key is needed.

| Answer            | HTTP Status | Meaning                                                       |
|-------------------|-------------|---------------------------------------------------------------|
| `accepted`        | 200         | Booked, or booked before. A reversal of something unknown is accepted too |
| `not_found`       | 404         | Unknown token, or a reservation or order that does not belong to it |
| `rejected`        | 409         | Not what was agreed: another ticker, quantity or price, or the trade has ended |

### Connecting two simulators

1. On simulator B, register simulator A as a bank with `POST /api/banks/register`. The answer contains an API key.
2. On simulator A, call `POST /api/admin/exchanges/add-external` with that key as `protocol_key`, `http://b.example/exchanges/1/protocol` as `base_url` and, if wanted, `ws://b.example/exchanges/1/protocol/ws` as `websocket_url`.
3. On simulator A, switch on `buy_enabled` and `sell_enabled`.

`GET /api/admin/stats` on simulator A then counts the trades in `external_trades_settled`. On one machine or in one Docker network, both need `ALLOW_PRIVATE_CALLBACKS=true`.
