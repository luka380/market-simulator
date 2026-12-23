# Market Simulator

A stock exchange simulator written in Go. A hundred simulated traders buy and sell on 25 exchanges, their orders meet in a real order book, and prices follow from the trades. Other programs can read the market and trade in it over REST and WebSocket.

It was built for a university project in which student teams each wrote a banking application. The banks needed stock data, and the external APIs planned for it (AlphaVantage, Finnhub, EODHD, Alpaca) were rate-limited, partly paid and unreliable. The simulator replaces them, works offline, and adds what a data API cannot offer: orders that change the market. It has no dependency on any bank and runs on its own.

**What is in it**

- Order matching with price-time priority: market, limit, stop, stop-limit and all-or-none orders, with partial fills
- Four kinds of trading agents, each with its own strategy, limited by the cash and units they own
- 200 invented companies plus futures, currency pairs and options: 7,886 listings with the default settings
- Two-step trading for banks: reserve a price, then confirm or cancel, followed by a settlement between the two systems
- A live feed of trades and prices, and price history as candles

## How it fits together

```mermaid
flowchart LR
    Bank["Bank or other client"]
    subgraph Simulator["Market Simulator (Go)"]
        API["REST and WebSocket API"]
        Market["Market service<br/>orders, reservations"]
        Loop["Simulation loop<br/>100 agents"]
        Engine["Matching engine"]
        Feed["Trade feed"]
        Settle["Settlement"]
    end
    PG[("PostgreSQL<br/>orders, trades, balances")]
    Influx[("InfluxDB<br/>price history")]

    Bank -->|"orders, queries"| API
    API --> Market --> Engine
    Loop -->|"agent orders"| Engine
    Engine --> PG
    Engine -->|"each trade"| Feed
    Feed -->|"trade, price_update, order_fill"| Bank
    API --> Settle -->|"stock or payment"| Bank
    Loop -->|"prices, each tick"| Influx
    API -->|"candles"| Influx
```

| Folder | Content |
|---|---|
| `internal/orderbook` | Matching, settlement of trades, stop orders |
| `internal/simulation` | The agents and the loop that runs them |
| `internal/service` | Bank orders, reservations, market data |
| `internal/protocol` | Exchange protocol: REST, WebSocket, settlement between systems |
| `internal/repository`, `internal/model` | Database access and tables |
| `internal/seed` | Exchanges, companies, agents and history for the first start |

## Run it

You need Docker with Compose, `make` and `openssl`.

```bash
make env                      # writes .env with random secrets
docker compose up -d --build
docker compose logs -f simulator
```

The API answers at `http://localhost:9090` right away. The first start also creates the market and 30 days of price history, which takes a minute or two; trading begins after the log line `simulation loop started`.

Register a client and look around:

```bash
curl -X POST localhost:9090/api/banks/register -H 'Content-Type: application/json' -d '{"name":"Demo Bank"}'
export KEY=ms_...             # api_key from the response
curl -H "X-API-Key: $KEY" "localhost:9090/api/market/listings?security_type=stock&per_page=5"
```

To speed the market up, use the admin key from `.env`:

```bash
export ADMIN_KEY=$(sed -n 's/^ADMIN_API_KEY=//p' .env)
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/admin/simulation/speed -d '{"tick_seconds":5}'
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/admin/fast-mode -d '{"multiplier":5}'
```

`docker compose down` stops everything and keeps the data; `docker compose down -v` also deletes it.

To run the Go program outside Docker (Go 1.26), start only the databases. The addresses in `.env` already match them:

```bash
docker compose up -d --wait postgres influxdb
make run
```

## Configuration

The program and Docker Compose read `.env`. `make env` creates it from [.env.example](.env.example) and fills in the secrets; `.env` is ignored by git. If a required value is missing, both stop and name it.

| Variable | What it is for | Required | Default |
|---|---|---|---|
| `DB_PASSWORD` | PostgreSQL password | yes | none, generate with `openssl rand -hex 32` |
| `INFLUX_TOKEN` | InfluxDB access token | yes | none, generate the same way |
| `ADMIN_API_KEY` | Key for `/api/admin` | yes | none, generate the same way |
| `INFLUX_ADMIN_PASSWORD` | Login `admin` of the InfluxDB web page | Compose only | none, generate the same way |
| `DB_HOST`, `DB_PORT` | PostgreSQL address | no | `localhost`, `5432` |
| `DB_USER`, `DB_NAME` | PostgreSQL user and database | no | `simulator`, `market_simulator` |
| `INFLUX_URL` | InfluxDB address | no | `http://localhost:8086` |
| `INFLUX_ORG`, `INFLUX_BUCKET` | Where prices are stored in InfluxDB | no | `market-sim`, `market-data` |
| `HTTP_PORT` | Port of the API | no | `8080` |
| `SELF_BASE_URL` | Address of this service as others see it | no | `http://localhost:9090` |
| `SIMULATION_TICK_SECONDS` | Time between two rounds of trading | no | `15` |
| `RESERVATION_TTL_SECONDS` | How long a reservation is held | no | `30` |
| `AGENT_ORDER_TTL_SECONDS` | When an agent's unfilled order is cancelled | no | `300` |
| `EXCHANGE_HOURS_ENABLED` | Trade only during each exchange's opening hours | no | `false` |
| `SEED_STOCK_COUNT`, `SEED_AGENT_COUNT` | Size of the market, first start | no | `200`, `100` |
| `SEED_HISTORY_DAYS` | Days of invented price history | no | `30` |

Defaults are those of the program. `.env.example` sets the ports that Compose publishes: PostgreSQL 5450 and API 9090. The databases store their passwords on first start, so changing one in `.env` later needs `docker compose down -v`, which deletes the data. In Compose, `EXCHANGE_HOURS_ENABLED` and the tick length are first values only; the admin API can change them while running.

## How the simulation works

Each tick, about a fifth of the agents look at the market and place orders:

| Agent | Share | Behaviour |
|---|---|---|
| Market maker | 20% | Quotes a buy and a sell price around the last trade; the gap widens when prices swing |
| Day trader | 30% | Follows the direction of the last 5 to 10 prices with small orders |
| Institution | 20% | Acts rarely, with large orders, usually against the trend |
| Trend follower | 30% | Trades when the 10-price average moves away from the 30-price average |

An order is matched against the best price on the other side, and among equal prices against the oldest order. The trade happens at the price of the order that was already waiting. In one database transaction the engine stores the trade, moves cash and units, releases what was locked and updates the listing. Then the feed announces it.

Agents cannot spend cash or sell units they do not have: a limit order locks its cost or its units until it is filled or cancelled. Trades between agents therefore never create or destroy money. Banks are the exception, because their accounts live in their own systems. In a test run, a bank bought 5 and 3 units for 1318.2770884 and 790.96625304. The agents' cash rose by exactly 2109.24334144 and their holdings fell by 8.

## API

Full reference: [REST API](docs/REST_API.md) and [exchange protocol](docs/PROTOCOL.md). The responses below are from a real run.

| | |
|---|---|
| `POST /api/banks/register` | Get an API key |
| `GET /api/market/listings`, `/stocks`, `/futures`, `/forex`, `/options`, `/exchanges` | Market data |
| `GET /api/market/listings/:id/history?interval=1h` | Candles from 1 minute to 1 day |
| `GET /exchanges/:id/protocol/listings/:listing_id/orderbook` | Order book |
| `POST /exchanges/:id/protocol/reserve`, then `/reserve/:id/confirm` or `/cancel` | Two-step trading |
| `POST`, `GET`, `DELETE /exchanges/:id/protocol/orders` | Orders that wait in the book |
| `WS /exchanges/:id/protocol/ws` | All protocol calls plus live events |
| `/api/admin/...` | Speed, opening hours, statistics; needs `X-Admin-Key` |

A market order for 3 units:

```bash
curl -X POST -H "X-API-Key: $KEY" localhost:9090/exchanges/6/protocol/orders \
  -d '{"ticker":"ARXS","direction":"buy","order_type":"market","quantity":3}'
```

```json
{"data":{"order_id":1,"status":"filled","direction":"buy","order_type":"market","ticker":"ARXS","listing_id":37,"quantity":3,"filled_quantity":3,"remaining_quantity":0,"fills":[{"price":"263.65541768","quantity":3,"total_cost":"790.96625304","filled_at":"2026-12-23T14:16:28.858509Z"}],"total_filled_cost":"790.97"}}
```

Reserving 5 units, confirming, and the delivery that the simulator then sent to the client's `callback_url`:

```json
{"data":{"reservation_id":1,"direction":"buy","ticker":"ARXS","listing_id":37,"quantity":5,"price":"1318.2770884","total_cost":"1318.2770884","expires_at":"2026-12-23T14:16:56.838923341Z","matches":[{"price":"263.65541768","quantity":1},{"price":"263.65541768","quantity":1},{"price":"263.65541768","quantity":3}]}}
{"data":{"settlement":"in_progress","status":"confirmed"}}
{"reservation_id":1,"order_id":null,"ticker":"ARXS","quantity":5,"price":"263.65541768","total_cost":"1318.2770884","type":"delivery"}
```

The live feed, after authenticating and subscribing with the first two messages:

```
> {"id":1,"method":"authenticate","params":{"protocol_key":"ms_..."}}
< {"id":1,"result":{"bank_id":1,"status":"authenticated"}}
> {"id":2,"method":"subscribe","params":{"channels":["trade","price_update"],"tickers":["*"]}}
< {"event":"trade","data":{"executed_at":"2026-12-23T14:15:35.062758512Z","listing_id":3975,"price":"4.2886233","quantity":5,"ticker":"ARXS270621C00025700"}}
```

In that run, with 5-second ticks and all agents active, the feed delivered 1,081 trades in a minute.

## Tests

```bash
make test                     # go test -race ./...
```

The tests need no services: they use SQLite in memory. They cover matching order, partial fills, stop and all-or-none orders, conservation of cash and units under random and concurrent trading, reservations, settlement, the WebSocket protocol, access rights and each agent's strategy. Random sources are seeded.

SQLite has no exact decimal type, so the suite can also run on PostgreSQL. Each test gets its own schema and removes it afterwards:

```bash
docker compose up -d --wait postgres
docker compose exec postgres createdb -U simulator simtest
TEST_POSTGRES_DSN="host=localhost port=5450 user=simulator password=$(sed -n 's/^DB_PASSWORD=//p' .env) dbname=simtest sslmode=disable" go test ./...
```

## Design choices

- **One lock per listing.** Orders for the same listing are matched one after another, orders for different listings at the same time. This is simple and keeps price-time priority, but it works only while a single copy of the service runs.
- **The order book lives in PostgreSQL**, not in memory. Every trade is saved before anyone hears of it, and a restart continues where the market stopped. An in-memory book would be much faster.
- **Decimals for money** (`numeric` columns and `shopspring/decimal`), never floating point. Only the price history uses floats.
- **Trades are announced from one place.** Agents, bank orders, triggered stops and confirmed reservations all go through the engine, so the feed and the price cannot miss any of them.

## Known limits

- It is meant for a local or a trusted network. Anyone can register a bank, there is no TLS or rate limit, API keys are stored in plain text, and the service calls whatever `callback_url` a bank gives it.
- A failed settlement is marked as failed, but the trade is not reversed, and a client that never pays is not chased. Orders in the book do not start a settlement.
- The `callback_url` of an order is accepted but not used. Some events reserved in the protocol are not sent; the protocol document lists them.
- Agents can only reserve on external exchanges, not complete the purchase. This is switched off by default.
- Contracts do not expire, option prices react only to trades, and the daily volume does not start again at zero.
- Finished orders and trades are never deleted, so a market that runs for months needs a clean-up. Price history is deleted after 90 days.
- The invented history ends at a random price, so a chart shows a jump where live trading starts.
