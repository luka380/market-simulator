# Market Simulator REST API

This document describes the market data and the admin endpoints. Trading (reservations and orders) is described in [PROTOCOL.md](PROTOCOL.md).

> **WebSocket Support:** The DEP protocol also supports WebSocket as an alternative transport at `ws://host/exchanges/:exchange_id/protocol/ws`. See `docs/PROTOCOL.md` for details.

Base URL: `/api`

## Authentication

Most endpoints require an API key passed via header:

```
X-API-Key: <api_key>
```

The operator creates API keys with the bank registration endpoint. They follow the format `ms_` followed by 64 hex characters.

Admin endpoints (`/api/admin/...`) and bank registration need the operator's key instead, the value of `ADMIN_API_KEY`. A bank key is not accepted there:

```
X-Admin-Key: <admin_api_key>
```

## Limits

`per_page` is capped at 500 and a request body at 1 MB.

Each bank may send 600 requests per minute (`RATE_LIMIT_PER_MINUTE`) to this API and the protocol API together. Requests without a valid bank key, including admin requests and opening a WebSocket, share one limit of the same size per IP address (per /64 network for IPv6). Above the limit the answer is `429` with the code `rate_limited`, and the `Retry-After` header holds the seconds to wait. Messages on an open WebSocket are not counted. `X-Forwarded-For` is ignored, so clients behind one reverse proxy share an address.

## Response Format

**Success:**
```json
{
  "data": { ... }
}
```

**Success (paginated):**
```json
{
  "data": [ ... ],
  "pagination": {
    "page": 1,
    "per_page": 20,
    "total": 100
  }
}
```

**Error:**
```json
{
  "error": {
    "code": "error_code",
    "message": "Human-readable message"
  }
}
```

---

## Banks

### Register a Bank

```
POST /api/banks/register
```

**Auth:** `X-Admin-Key`

**Request Body:**
```json
{
  "name": "My Bank"
}
```

**Response:**
```json
{
  "data": {
    "id": 1,
    "name": "My Bank",
    "api_key": "ms_abcdef1234...",
    "created_at": "2026-01-15T10:00:00Z"
  }
}
```

The key is shown only in this response. The simulator stores its SHA-256 hash, so a lost key cannot be recovered; the bank has to be registered again.

### Get Current Bank

```
GET /api/banks/me
```

**Auth:** Required

**Response:**
```json
{
  "data": {
    "id": 1,
    "name": "My Bank",
    "created_at": "2026-01-15T10:00:00Z"
  }
}
```

---

## Exchanges

### List All Exchanges

```
GET /api/market/exchanges
```

**Auth:** Required

| Parameter  | Type   | In    | Description                          | Default |
|------------|--------|-------|--------------------------------------|---------|
| `currency` | string | query | Filter by currency, e.g. `USD`       | —       |
| `polity`   | string | query | Filter by country, e.g. `Japan`      | —       |
| `search`   | string | query | Part of the name, acronym or MIC     | —       |

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "name": "New York Stock Exchange",
      "acronym": "NYSE",
      "mic_code": "XNYS",
      "polity": "US",
      "currency": "USD",
      "time_zone": "America/New_York",
      "open_time": "09:30",
      "close_time": "16:00",
      "pre_market_open": "04:00",
      "post_market_close": "20:00",
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T10:00:00Z"
    }
  ]
}
```

### Get Exchange by ID

```
GET /api/market/exchanges/:id
```

**Auth:** Required

| Parameter | Type | In   | Description |
|-----------|------|------|-------------|
| `id`      | uint | path | Exchange ID |

### List Exchange Listings

```
GET /api/market/exchanges/:id/listings
```

**Auth:** Required

| Parameter       | Type   | In    | Description                           | Default |
|-----------------|--------|-------|---------------------------------------|---------|
| `id`            | uint   | path  | Exchange ID                           | —       |
| `security_type` | string | query | Filter: stock, futures, forex, option | —       |
| `page`          | int    | query | Page number                           | 1       |
| `per_page`      | int    | query | Items per page                        | 20      |

**Response:** Paginated array of Listing objects.

---

## Exchange Discovery & Registration

### Discover All Exchanges

```
GET /api/exchanges
```

**Auth:** Required

Returns a unified list of simulated (internal) and external exchanges.

| Parameter | Type   | In    | Description                                      | Default |
|-----------|--------|-------|--------------------------------------------------|---------|
| `source`  | string | query | Filter: `simulated`, `external`, `bank`, `manual` | —       |

**Response:**
```json
{
  "data": [
    {
      "id": "sim-1",
      "name": "New York Stock Exchange",
      "url": "http://localhost:8080/exchanges/1/protocol",
      "source": "simulated",
      "active": true
    },
    {
      "id": "ext-1",
      "name": "Partner Bank Exchange",
      "url": "https://partner.example.com/protocol",
      "source": "bank",
      "active": true
    }
  ]
}
```

### Register External Exchange

```
POST /api/exchanges/register-external
```

**Auth:** Required (bank API key)

Registers the exchange of a bank, so that simulated agents can trade there. The simulator sends the generated `protocol_key` with its calls to the bank. It connects only to public addresses unless `ALLOW_PRIVATE_CALLBACKS` is `true`; see the protocol document.

**Request Body:**
```json
{
  "name": "Partner Bank Exchange",
  "base_url": "https://partner.example.com/protocol",
  "websocket_url": "wss://partner.example.com/protocol/ws"
}
```

`websocket_url` is optional. If it is given, the simulator prefers it.

**Response:** `201 Created`
```json
{
  "data": {
    "id": 1,
    "name": "Partner Bank Exchange",
    "base_url": "https://partner.example.com/protocol",
    "source": "bank",
    "bank_id": 3,
    "protocol_key": "dep_abc123...",
    "active": true,
    "websocket_url": "wss://partner.example.com/protocol/ws",
    "created_at": "2026-01-15T10:00:00Z",
    "updated_at": "2026-01-15T10:00:00Z"
  }
}
```

### Admin Add External Exchange

```
POST /api/admin/exchanges/add-external
```

**Auth:** `X-Admin-Key`

Registers any external exchange. `protocol_key` is the key that this exchange has given to the simulator; without one, a key is generated. `websocket_url` is optional.

**Request Body:**
```json
{
  "name": "Faculty Team B Exchange",
  "base_url": "https://team-b.example.com/protocol",
  "protocol_key": "ms_key_from_team_b",
  "websocket_url": "wss://team-b.example.com/protocol/ws"
}
```

**Response:** `201 Created` (same shape as Register External Exchange)

### Deactivate External Exchange

```
DELETE /api/exchanges/external/:id
DELETE /api/admin/exchanges/external/:id
```

**Auth:** Required. A bank can deactivate only exchanges that it registered; the admin route (`X-Admin-Key`) works for all of them.

| Parameter | Type | In   | Description          |
|-----------|------|------|----------------------|
| `id`      | uint | path | External exchange ID |

**Response:**
```json
{
  "data": {
    "status": "deactivated"
  }
}
```

---

## Stocks

### List Stocks

```
GET /api/market/stocks
```

**Auth:** Required

| Parameter     | Type   | In    | Description                                              | Default |
|---------------|--------|-------|----------------------------------------------------------|---------|
| `page`        | int    | query | Page number                                              | 1       |
| `per_page`    | int    | query | Items per page                                           | 20      |
| `exchange_id` | uint   | query | Filter by exchange (resolved via listings join)          | —       |
| `sector`      | string | query | Filter by sector                                         | —       |
| `search`      | string | query | Part of the ticker or name                               | —       |

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "ticker": "AAPL",
      "name": "Apple Inc.",
      "outstanding_shares": 15000000000,
      "dividend_yield": "0.55",
      "exchange_id": 1,
      "sector": "Technology",
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T10:00:00Z"
    }
  ],
  "pagination": { "page": 1, "per_page": 20, "total": 150 }
}
```

### Get Stock by Ticker

```
GET /api/market/stocks/:ticker
```

**Auth:** Required

| Parameter | Type   | In   | Description              |
|-----------|--------|------|--------------------------|
| `ticker`  | string | path | Stock ticker (e.g. AAPL) |

### Get Stock Listings

```
GET /api/market/stocks/:ticker/listings
```

**Auth:** Required

Returns all exchange listings for a given stock.

| Parameter | Type   | In   | Description  |
|-----------|--------|------|--------------|
| `ticker`  | string | path | Stock ticker |

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "security_id": 1,
      "security_type": "stock",
      "exchange_id": 1,
      "price": "175.50",
      "last_trade_price": "175.55",
      "open": "174.50",
      "high": "178.00",
      "low": "174.25",
      "previous_close": "174.25",
      "change": "1.25",
      "volume": 52340000,
      "last_refresh": "2026-01-15T16:00:00Z",
      "version": 42,
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T16:00:00Z"
    }
  ]
}
```

`open`, `high`, `low` and `volume` belong to the current trading day, and `change` is the difference between `price` and `previous_close`, the last price of the day before. A trading day ends at midnight UTC of the [market clock](../README.md#market-time). `last_refresh` is the real time of the last change.

`price` is the middle between the best bid and the best ask. While one side of the order book is empty it is `last_trade_price`, which is `0` before the first trade. The price is updated after every trade and at the end of every tick.

---

## Futures

### List Futures

```
GET /api/market/futures
```

**Auth:** Required

| Parameter  | Type | In    | Description    | Default |
|------------|------|-------|----------------|---------|
| `page`     | int  | query | Page number    | 1       |
| `per_page` | int  | query | Items per page | 20      |
| `exchange_id` | uint | query | Filter by exchange | — |
| `settlement_before` | string | query | Only contracts that settle before this date, e.g. `2026-06-01` | — |

Expired contracts are left out. They can still be read by ticker.

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "ticker": "CLF26",
      "name": "Crude Oil Jan 2026",
      "contract_size": 1000,
      "contract_unit": "barrels",
      "settlement_date": "2026-01-20T00:00:00Z",
      "exchange_id": 1,
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T10:00:00Z"
    }
  ],
  "pagination": { "page": 1, "per_page": 20, "total": 50 }
}
```

### Get Futures by Ticker

```
GET /api/market/futures/:ticker
```

**Auth:** Required

| Parameter | Type   | In   | Description    |
|-----------|--------|------|----------------|
| `ticker`  | string | path | Futures ticker |

---

## Forex

### List Forex Pairs

```
GET /api/market/forex
```

**Auth:** Required

| Parameter       | Type   | In    | Description                       | Default |
|-----------------|--------|-------|-----------------------------------|---------|
| `base_currency` | string | query | Filter by base currency, e.g. `EUR` | —     |
| `liquidity`     | string | query | `high`, `medium` or `low`         | —       |

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "ticker": "EUR/USD",
      "name": "Euro / US Dollar",
      "base_currency": "EUR",
      "quote_currency": "USD",
      "liquidity": "high",
      "exchange_id": 1,
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T10:00:00Z"
    }
  ]
}
```

### Get Forex Pair by Ticker

```
GET /api/market/forex/:ticker
```

**Auth:** Required

| Parameter | Type   | In   | Description                |
|-----------|--------|------|----------------------------|
| `ticker`  | string | path | Currency pair without the slash, e.g. `EURUSD`; `EUR%2FUSD` works too |

---

## Options

### List Options

```
GET /api/market/options
```

**Auth:** Required

| Parameter  | Type | In    | Description              | Default |
|------------|------|-------|--------------------------|---------|
| `page`     | int  | query | Page number              | 1       |
| `per_page` | int  | query | Items per page           | 20      |
| `stock_id` | uint | query | Filter by underlying stock | —     |
| `stock_ticker` | string | query | Filter by the ticker of the underlying stock | — |
| `option_type` | string | query | `CALL` or `PUT` | — |
| `settlement_date` | string | query | Only options that settle on this date, e.g. `2026-06-01` | — |

Expired options are left out. They can still be read by ticker.

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "ticker": "AAPL260116C00200000",
      "name": "AAPL Call 200 Jan 2026",
      "stock_id": 1,
      "option_type": "CALL",
      "strike_price": "200.00",
      "implied_volatility": "0.32",
      "premium": "5.75",
      "open_interest": 12500,
      "settlement_date": "2026-01-16T00:00:00Z",
      "version": 10,
      "created_at": "2026-01-15T10:00:00Z",
      "updated_at": "2026-01-15T10:00:00Z"
    }
  ],
  "pagination": { "page": 1, "per_page": 20, "total": 300 }
}
```

### Get Option by Ticker

```
GET /api/market/options/:ticker
```

**Auth:** Required

| Parameter | Type   | In   | Description   |
|-----------|--------|------|---------------|
| `ticker`  | string | path | Option ticker |

---

## Listings

### List Listings

```
GET /api/market/listings
```

**Auth:** Required

| Parameter       | Type   | In    | Description                                        | Default |
|-----------------|--------|-------|----------------------------------------------------|---------|
| `page`          | int    | query | Page number                                        | 1       |
| `per_page`      | int    | query | Items per page                                     | 20      |
| `security_type` | string | query | Filter by type (stock, futures, forex, option) | —       |
| `exchange_id`   | uint   | query | Filter by exchange                                 | —       |

### Get Listing by ID

```
GET /api/market/listings/:id
```

**Auth:** Required

| Parameter | Type | In   | Description |
|-----------|------|------|-------------|
| `id`      | uint | path | Listing ID  |

The listing of an expired contract has the field `expired_at`. It cannot be traded and is in no list any more, but this call still returns it. When a contract expires, a new one of the same kind is listed and the simulated agents hold the same number of units of it. No cash is paid.

### Get Daily Price History

```
GET /api/market/listings/:id/daily
```

**Auth:** Required

| Parameter | Type | In    | Description          | Default |
|-----------|------|-------|----------------------|---------|
| `id`      | uint | path  | Listing ID           | —       |
| `days`    | int  | query | Number of days (>=1) | 30      |

Contains the trading days that have ended, newest first.

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "listing_id": 1,
      "date": "2026-01-15T00:00:00Z",
      "open": "174.00",
      "high": "178.00",
      "low": "173.50",
      "close": "175.50",
      "volume": 52340000
    }
  ]
}
```

### Get OHLCV Candle History

```
GET /api/market/listings/:id/history
```

**Auth:** Required

Returns OHLCV candle data from InfluxDB. All times are market time, which differs from real time if `MARKET_CLOCK_SPEED` is above 1.

| Parameter  | Type   | In    | Description                                      | Default     |
|------------|--------|-------|--------------------------------------------------|-------------|
| `id`       | uint   | path  | Listing ID                                       | —           |
| `interval` | string | query | Candle interval: 1m, 5m, 15m, 1h, 4h, 1d | 1h          |
| `from`     | string | query | Start time (RFC3339)                             | 30 days ago |
| `to`       | string | query | End time (RFC3339)                               | now         |

Candles begin at whole intervals of the clock in UTC, for example at every full hour. The answer contains every candle that overlaps the time from `from` to `to`; only the one that is still running changes from one request to the next. Intervals under one hour in which nothing changed can be missing; the price is then the last `close`.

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

## Admin

### Toggle Exchange Hours

```
POST /api/admin/exchanges/toggle-hours
```

**Auth:** `X-Admin-Key`

Toggles whether exchange operating hours are enforced. When disabled, trading is allowed at any time.

**Response:**
```json
{
  "data": {
    "exchange_hours_enabled": false
  }
}
```

### Set Simulation Speed

```
POST /api/admin/simulation/speed
```

**Auth:** `X-Admin-Key`

**Request Body:**
```json
{
  "tick_seconds": 5
}
```

| Field          | Type | Required | Description                  |
|----------------|------|----------|------------------------------|
| `tick_seconds` | int  | yes      | Seconds per tick (1 to 300)  |

**Response:**
```json
{
  "data": {
    "tick_seconds": 5
  }
}
```

### Get Agent Counts

```
GET /api/admin/agents
```

**Auth:** `X-Admin-Key`

Returns agent counts grouped by archetype.

**Response:**
```json
{
  "data": [
    { "archetype": "market_maker", "count": 10 },
    { "archetype": "day_trader", "count": 15 },
    { "archetype": "institutional", "count": 5 },
    { "archetype": "trend_follower", "count": 8 }
  ]
}
```

### Get Market Stats

```
GET /api/admin/stats
```

**Auth:** `X-Admin-Key`

**Response:**
```json
{
  "data": {
    "total_listings": 500,
    "total_trades": 125000,
    "todays_volume": 48210,
    "active_orders": 3200,
    "active_reservations": 45,
    "total_agents": 38,
    "registered_banks": 12,
    "external_trades_open": 2,
    "external_trades_settled": 310,
    "external_trades_failed": 4
  }
}
```

`todays_volume` counts the units traded since the trading day began. Expired contracts and deleted trades are not counted; trades between agents are deleted after a day. The last three figures are about [external exchanges](PROTOCOL.md#8-the-simulator-as-a-client).

### Get Fast Mode

```
GET /api/admin/fast-mode
```

**Auth:** `X-Admin-Key`

**Response:**
```json
{
  "data": {
    "fast_mode_multiplier": 1.0
  }
}
```

### Set Fast Mode

```
POST /api/admin/fast-mode
```

**Auth:** `X-Admin-Key`

**Request Body:**
```json
{
  "multiplier": 2.5
}
```

| Field        | Type  | Required | Description                      |
|--------------|-------|----------|----------------------------------|
| `multiplier` | float | yes      | Volatility multiplier (0.1–10.0) |

**Response:**
```json
{
  "data": {
    "fast_mode_multiplier": 2.5
  }
}
```

### Get Agent External Trading

```
GET /api/admin/agent-external-trading
```

**Auth:** `X-Admin-Key`

**Response:**
```json
{
  "data": {
    "buy_enabled": false,
    "sell_enabled": false
  }
}
```

### Set Agent External Trading

```
POST /api/admin/agent-external-trading
```

**Auth:** `X-Admin-Key`

Lets the simulated agents buy and sell on the registered external exchanges, see [section 8 of the protocol](PROTOCOL.md#8-the-simulator-as-a-client). Both fields are required. What the agents have begun is completed after switching off.

**Request Body:**
```json
{
  "buy_enabled": true,
  "sell_enabled": true
}
```

**Response:**
```json
{
  "data": {
    "buy_enabled": true,
    "sell_enabled": true
  }
}
```

### Conservation Audit

```
GET /api/admin/conservation-check
```

**Auth:** `X-Admin-Key`

Adds up the cash and units of all agents and compares them with what should be there: what the market was created with, plus everything clients brought in or took out by trading with agents. It also checks that no agent has locked more than it owns. If something is wrong, `conservation_ok` is `false` and `problems` says what.

**Response:** (one entry in `stocks_by_listing` for each listing that agents hold)
```json
{
  "data": {
    "total_agent_cash": "150000303",
    "expected_agent_cash": "150000303",
    "total_locked_cash": "2340000",
    "total_available_cash": "147660303",
    "stocks_by_listing": [
      {"listing_id": 1, "total_held": 4997, "expected": 4997, "total_locked": 200, "total_available": 4797}
    ],
    "conservation_ok": true,
    "problems": []
  }
}
```

While the first start is still creating the market, the answer is `503` with the code `not_ready`.
