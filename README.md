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

Register a client with the admin key from `.env` and look around:

```bash
export ADMIN_KEY=$(sed -n 's/^ADMIN_API_KEY=//p' .env)
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/banks/register -d '{"name":"Demo Bank"}'
export KEY=ms_...             # api_key from the response, which is shown only once
curl -H "X-API-Key: $KEY" "localhost:9090/api/market/listings?security_type=stock&per_page=5"
```

To speed the market up:

```bash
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
| `SETTLEMENT_TIMEOUT_SECONDS` | How long a client has to pay after it confirmed, at least 15 | no | `60` |
| `RATE_LIMIT_PER_MINUTE` | REST requests per minute for each bank, and for each address without a bank key | no | `600` |
| `ALLOW_PRIVATE_CALLBACKS` | Let the simulator call banks on private and loopback addresses; for local development only | no | `false` |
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

Agents cannot spend cash or sell units they do not have: a limit order locks its cost or its units until it is filled or cancelled. Trades between agents therefore never create or destroy money. Banks are the exception, because their accounts live in their own systems. In a test run, a bank bought 5 and 3 units for 1334.84198305 and 800.90518983. The agents' cash rose by exactly 2135.74717288 and their holdings fell by 8.

## API

Full reference: [REST API](docs/REST_API.md) and [exchange protocol](docs/PROTOCOL.md). The responses below are from a real run.

| | |
|---|---|
| `POST /api/banks/register` | Create a client and its API key; needs `X-Admin-Key` |
| `GET /api/market/listings`, `/stocks`, `/futures`, `/forex`, `/options`, `/exchanges` | Market data |
| `GET /api/market/listings/:id/history?interval=1h` | Candles from 1 minute to 1 day |
| `GET /exchanges/:id/protocol/listings/:listing_id/orderbook` | Order book |
| `POST /exchanges/:id/protocol/reserve`, then `/reserve/:id/confirm` or `/cancel` | Two-step trading, see below |
| `POST`, `GET`, `DELETE /exchanges/:id/protocol/orders` | Orders that wait in the book |
| `WS /exchanges/:id/protocol/ws` | All protocol calls plus live events |
| `/api/admin/...` | Speed, opening hours, statistics; needs `X-Admin-Key` |

A market order for 3 units:

```bash
curl -X POST -H "X-API-Key: $KEY" localhost:9090/exchanges/6/protocol/orders \
  -d '{"ticker":"ARXS","direction":"buy","order_type":"market","quantity":3}'
```

```json
{"data":{"order_id":1,"status":"filled","direction":"buy","order_type":"market","ticker":"ARXS","listing_id":37,"quantity":3,"filled_quantity":3,"remaining_quantity":0,"fills":[{"price":"266.96839661","quantity":2,"total_cost":"533.93679322","filled_at":"2026-12-23T14:41:48.744419Z"},{"price":"266.96839661","quantity":1,"total_cost":"266.96839661","filled_at":"2026-12-23T14:41:48.749128Z"}],"total_filled_cost":"800.91"}}
```

### Reserve, confirm, pay

A reservation holds a price for 30 seconds. After the client confirms, the simulator delivers the stock to the client's `callback_url` and waits up to 60 seconds for the payment. Only then is the trade made. If the delivery fails or the payment does not arrive, the reserved orders go back to the book and the client receives a reversal.

To try this without writing a server, let the simulator play the client as well: it accepts deliveries at `/protocol/receive-stock`. Its own address is a loopback address, which has to be allowed first:

```bash
ALLOW_PRIVATE_CALLBACKS=true docker compose up -d   # restarts the simulator with this setting
sleep 10                                            # until it answers again
export API=localhost:9090/exchanges/6/protocol
curl -X POST -H "X-API-Key: $KEY" $API/reserve -d '{"ticker":"ARXS","direction":"buy","quantity":5}'
```

```json
{"data":{"reservation_id":2,"direction":"buy","ticker":"ARXS","listing_id":37,"quantity":5,"price":"1334.84198305","total_cost":"1334.84198305","expires_at":"2026-12-23T14:41:10.230107458Z","matches":[{"price":"266.96839661","quantity":5}]}}
```

If the answer is `insufficient liquidity`, nobody is selling that many units at the moment; try again after a few ticks. Confirm and pay with the `reservation_id` and `total_cost` from your own response:

```bash
export ID=2 COST=1334.84198305
curl -X POST -H "X-API-Key: $KEY" $API/reserve/$ID/confirm -d '{"callback_url":"http://localhost:8080/protocol"}'
curl -X POST -H "X-API-Key: $KEY" $API/receive-payment \
  -d "{\"reservation_id\":$ID,\"amount\":\"$COST\",\"currency\":\"USD\",\"type\":\"payment\"}"
curl -H "X-API-Key: $KEY" $API/reserve/$ID   # "status":"confirmed"
```

The log shows both sides (`docker compose logs simulator | grep -E 'settlement|received'`):

```
received stock delivery: ARXS x5 @ 266.96839661 (reservation 2)
settlement 2: stock delivered, waiting for payment
settlement 2: settled
```

### Live feed

After authenticating and subscribing with the first two messages:

```
> {"id":1,"method":"authenticate","params":{"protocol_key":"ms_..."}}
< {"id":1,"result":{"bank_id":1,"status":"authenticated"}}
> {"id":2,"method":"subscribe","params":{"channels":["trade","price_update"],"tickers":["*"]}}
< {"event":"trade","data":{"executed_at":"2026-12-23T14:15:35.062758512Z","listing_id":3975,"price":"4.2886233","quantity":5,"ticker":"ARXS270621C00025700"}}
```

In a test run with 5-second ticks and all agents active, the feed delivered 1,081 trades in a minute.

## Tests

```bash
make test                     # go test -race ./...
```

The tests need no services: they use SQLite in memory. They cover matching order, partial fills, stop and all-or-none orders, conservation of cash and units under random and concurrent trading, reservations, settlement and its failures, the WebSocket protocol, access rights, rate limits, blocked callback addresses and each agent's strategy. Random sources are seeded.

SQLite has no exact decimal type, so the suite can also run on PostgreSQL. Each test gets its own schema and removes it afterwards:

```bash
docker compose up -d --wait postgres
docker compose exec postgres createdb -U simulator simtest
TEST_POSTGRES_DSN="host=localhost port=5450 user=simulator password=$(sed -n 's/^DB_PASSWORD=//p' .env) dbname=simtest sslmode=disable" go test ./...
```

## Design choices

- **One lock per listing.** Orders for the same listing are matched one after another, orders for different listings at the same time. This is simple and keeps price-time priority, but it works only while a single copy of the service runs.
- **The order book lives in PostgreSQL**, not in memory. Every trade is saved before anyone hears of it, and a restart continues where the market stopped. An in-memory book would be much faster.
- **No trade before payment.** A confirmed reservation keeps its orders locked until stock and money have changed hands. A failed settlement therefore only has to unlock them, and never has to take money or units back from someone who may have spent them.
- **Addresses from clients are checked when connecting**, after the name was looked up, so a DNS entry that points to an internal address does not get past the check.
- **Decimals for money** (`numeric` columns and `shopspring/decimal`), never floating point. Only the price history uses floats.
- **Trades are announced from one place.** Agents, bank orders, triggered stops and confirmed reservations all go through the engine, so the feed and the price cannot miss any of them.

## Known limits

- There is no TLS. Put a reverse proxy in front of the service before you open it to a network you do not trust. All clients behind the proxy then count as one address for the rate limit; limits per bank still work.
- Request counts are kept in memory and start again when the service restarts. Messages on an open WebSocket are not limited.
- Only banks have hashed keys. The keys the simulator itself uses to call exchanges of banks are stored as they are, because it has to send them.
- A client that confirms and does not pay blocks the reserved orders until the deadline.
- A reversal is sent once and not repeated. Orders in the book do not start a settlement; the client books their fills itself.
- The `callback_url` of an order is accepted but not used. Some events reserved in the protocol are not sent; the protocol document lists them.
- Agents can only reserve on external exchanges, not complete the purchase. This is switched off by default.
- Contracts do not expire, option prices react only to trades, and the daily volume does not start again at zero.
- Finished orders and trades are never deleted, so a market that runs for months needs a clean-up. Price history is deleted after 90 days.
- The invented history ends at a random price, so a chart shows a jump where live trading starts.
