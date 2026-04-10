# Market Simulator REST API

> **Note:** Trading endpoints (reserve/confirm, orders) have moved to the Protocol API at `/exchanges/:exchange_id/protocol/...`. This document covers the read-only Data API and admin endpoints. See `docs/PROTOCOL.md` for the trading protocol specification.

> **WebSocket Support:** The DEP protocol also supports WebSocket as an alternative transport at `ws://host/exchanges/:exchange_id/protocol/ws`. See `docs/PROTOCOL.md` for details.

Base URL: `/api`

## Authentication

Most endpoints require an API key passed via header:

```
X-API-Key: <api_key>
```

API keys are obtained through the bank registration endpoint and follow the format `ms_` followed by 64 hex characters.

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

**Auth:** None (public)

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
    "api_key": "ms_abcdef1234...",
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
      "source": "simulated"
    },
    {
      "id": "ext-1",
      "name": "Partner Bank Exchange",
      "url": "https://partner.example.com/protocol",
      "source": "bank"
    }
  ]
}
```

### Register External Exchange

```
POST /api/exchanges/register-external
```

**Auth:** Required (bank API key)

Registers an external exchange from a bank. A protocol key is auto-generated.

**Request Body:**
```json
{
  "name": "Partner Bank Exchange",
  "base_url": "https://partner.example.com/protocol"
}
```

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
    "created_at": "2026-01-15T10:00:00Z",
    "updated_at": "2026-01-15T10:00:00Z"
  }
}
```

### Admin Add External Exchange

```
POST /api/admin/exchanges/add-external
```

**Auth:** Required

Manually registers an external exchange (admin use). A protocol key can be supplied or auto-generated.

**Request Body:**
```json
{
  "name": "Faculty Team B Exchange",
  "base_url": "https://team-b.example.com/protocol",
  "protocol_key": "dep_optional_custom_key"
}
```

**Response:** `201 Created` (same shape as Register External Exchange)

### Deactivate External Exchange

```
DELETE /api/exchanges/external/:id
```

**Auth:** Required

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
      "high": "178.00",
      "low": "174.25",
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

**Response:**
```json
{
  "data": [
    {
      "id": 1,
      "ticker": "EURUSD",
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
| `ticker`  | string | path | Forex pair (e.g. EURUSD)   |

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

### Get Daily Price History

```
GET /api/market/listings/:id/daily
```

**Auth:** Required

| Parameter | Type | In    | Description          | Default |
|-----------|------|-------|----------------------|---------|
| `id`      | uint | path  | Listing ID           | —       |
| `days`    | int  | query | Number of days (>=1) | 30      |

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

Returns OHLCV candle data from InfluxDB.

| Parameter  | Type   | In    | Description                                      | Default     |
|------------|--------|-------|--------------------------------------------------|-------------|
| `id`       | uint   | path  | Listing ID                                       | —           |
| `interval` | string | query | Candle interval: 1m, 5m, 15m, 1h, 4h, 1d | 1h          |
| `from`     | string | query | Start time (RFC3339)                             | 30 days ago |
| `to`       | string | query | End time (RFC3339)                               | now         |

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

## Reservations

The reservation system provides a two-step trading flow: reserve order book entries, then confirm or cancel.

### Create Reservation

```
POST /api/market/reserve
```

**Auth:** Required

**Request Body:**
```json
{
  "listing_id": 1,
  "direction": "buy",
  "quantity": 100
}
```

| Field        | Type   | Required | Description                |
|--------------|--------|----------|----------------------------|
| `listing_id` | uint   | yes      | Listing to trade           |
| `direction`  | string | yes      | `buy` or `sell`            |
| `quantity`   | int    | yes      | Number of units (positive) |

**Response:**
```json
{
  "data": {
    "reservation_id": 1,
    "direction": "buy",
    "total_quantity": 100,
    "total_price": "17550.00",
    "expires_at": "2026-01-15T10:05:00Z",
    "matches": [
      {
        "entry_id": 42,
        "price": "175.50",
        "quantity": 100
      }
    ],
    "securities_delta": "+100",
    "cost_delta": "-17550.00"
  }
}
```

### Confirm Reservation

```
POST /api/market/reserve/:id/confirm
```

**Auth:** Required

| Parameter | Type | In   | Description    |
|-----------|------|------|----------------|
| `id`      | uint | path | Reservation ID |

**Response:**
```json
{
  "data": {
    "status": "confirmed"
  }
}
```

### Cancel Reservation

```
POST /api/market/reserve/:id/cancel
```

**Auth:** Required

| Parameter | Type | In   | Description    |
|-----------|------|------|----------------|
| `id`      | uint | path | Reservation ID |

**Response:**
```json
{
  "data": {
    "status": "cancelled"
  }
}
```

### Get Reservation

```
GET /api/market/reserve/:id
```

**Auth:** Required

| Parameter | Type | In   | Description    |
|-----------|------|------|----------------|
| `id`      | uint | path | Reservation ID |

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
      {
        "entry_id": 42,
        "price": "175.50",
        "quantity": 100
      }
    ]
  }
}
```

---

## Orders

### Place Order

```
POST /api/market/orders
```

**Auth:** Required  
**Status:** `201 Created`

**Request Body:**
```json
{
  "listing_id": 1,
  "direction": "buy",
  "order_type": "limit",
  "quantity": 50,
  "limit_value": "175.00",
  "stop_value": null,
  "all_or_none": false
}
```

| Field         | Type    | Required                         | Description                    |
|---------------|---------|----------------------------------|--------------------------------|
| `listing_id`  | uint    | yes                              | Listing to trade               |
| `direction`   | string  | yes                              | `buy` or `sell`                |
| `order_type`  | string  | yes                              | `market`, `limit`, `stop`, `stop_limit` |
| `quantity`    | int     | yes                              | Number of units (positive)     |
| `limit_value` | decimal | yes for `limit`, `stop_limit`    | Limit price                    |
| `stop_value`  | decimal | yes for `stop`, `stop_limit`     | Stop trigger price             |
| `all_or_none` | bool    | no                               | Fill entirely or not at all    |

**Response:**
```json
{
  "data": {
    "order_id": 1,
    "bank_id": 1,
    "listing_id": 1,
    "status": "active",
    "direction": "buy",
    "order_type": "limit",
    "quantity": 50,
    "filled_quantity": 0,
    "remaining_quantity": 50,
    "limit_value": "175.00",
    "stop_value": null,
    "all_or_none": false,
    "fills": [],
    "total_filled_cost": "0.00",
    "securities_delta": "0",
    "cost_delta": "0.00",
    "created_at": "2026-01-15T10:00:00Z",
    "updated_at": "2026-01-15T10:00:00Z"
  }
}
```

### List Orders

```
GET /api/market/orders
```

**Auth:** Required

| Parameter     | Type   | In    | Description                              | Default |
|---------------|--------|-------|------------------------------------------|---------|
| `status`      | string | query | Filter: active, filled, cancelled        | —       |
| `direction`   | string | query | Filter: buy, sell                        | —       |
| `listing_id`  | uint   | query | Filter by listing                        | —       |
| `exchange_id` | uint   | query | Filter by exchange (via listing join)    | —       |

**Response:** Array of order objects (same structure as Place Order response).

### Get Order by ID

```
GET /api/market/orders/:id
```

**Auth:** Required

| Parameter | Type | In   | Description |
|-----------|------|------|-------------|
| `id`      | uint | path | Order ID    |

### Cancel Order

```
DELETE /api/market/orders/:id
```

**Auth:** Required

| Parameter | Type | In   | Description |
|-----------|------|------|-------------|
| `id`      | uint | path | Order ID    |

**Response:**
```json
{
  "data": {
    "status": "cancelled"
  }
}
```

---

## Admin

### Toggle Exchange Hours

```
POST /api/admin/exchanges/toggle-hours
```

**Auth:** Required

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

**Auth:** Required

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

**Auth:** Required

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

**Auth:** Required

**Response:**
```json
{
  "data": {
    "total_listings": 500,
    "total_trades": 125000,
    "active_orders": 3200,
    "active_reservations": 45,
    "total_agents": 38,
    "registered_banks": 12
  }
}
```

### Get Fast Mode

```
GET /api/admin/fast-mode
```

**Auth:** Required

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

**Auth:** Required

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

**Auth:** Required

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

**Auth:** Required

**Request Body:**
```json
{
  "buy_enabled": true,
  "sell_enabled": false
}
```

**Response:**
```json
{
  "data": {
    "buy_enabled": true,
    "sell_enabled": false
  }
}
```

### Conservation Audit

```
GET /api/admin/conservation-check
```

**Auth:** Required

**Response:**
```json
{
  "data": {
    "total_agent_cash": "150000000.00",
    "total_locked_cash": "2340000.00",
    "total_available_cash": "147660000.00",
    "conservation_ok": true
  }
}
```
