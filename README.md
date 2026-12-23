# Market Simulator

A stock exchange simulator written in Go. A hundred simulated traders buy and sell on 101 exchanges, their orders meet in a real order book, and prices follow from it. Other programs can read the market and trade in it over REST and WebSocket, and two simulators can trade with each other.

It was built for a university project in which student teams each wrote a banking application. The banks needed stock data, and the external APIs planned for it (AlphaVantage, Finnhub, EODHD, Alpaca) were rate-limited, partly paid and unreliable. The simulator replaces them, works offline, and adds what a data API cannot offer: orders that change the market. It has no dependency on any bank and runs on its own. This repository holds only the simulator; the banking applications of the teams are not part of it.

**What is in it**

- Order matching with price-time priority: market, limit, stop, stop-limit and all-or-none orders, with partial fills
- Four kinds of trading agents, each with its own strategy, limited by the cash and units they own
- 200 invented companies plus futures, currency pairs and options: 7,894 listings with the default settings
- Two-step trading for banks: reserve a price, then confirm or cancel, followed by a settlement between the two systems that is undone on both sides if it fails
- Agents that trade on other exchanges with the same protocol, for example on a second simulator
- Trading days, expiring futures and options, and a market clock that can run faster than real time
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
        Ext["External trading"]
    end
    PG[("PostgreSQL<br/>orders, trades, balances")]
    Influx[("InfluxDB<br/>price history")]
    Cache[("Redis protocol cache<br/>prices, order books")]
    Other["Other exchange or simulator"]

    Bank -->|"orders, queries"| API
    API --> Market --> Engine
    Loop -->|"agent orders"| Engine
    Engine --> PG
    Engine -->|"each trade"| Feed
    Feed -->|"trade, price_update, order_fill"| Bank
    API --> Settle -->|"stock or payment"| Bank
    Loop -->|"prices, each tick"| Influx
    API -->|"candles"| Influx
    API -->|"reads"| Cache
    Loop --> Ext <-->|"orders, stock, payment"| Other
```

| Folder | Content |
|---|---|
| `cmd`, `internal/app` | Start of the program; how its parts are connected |
| `internal/orderbook` | Matching, settlement of trades, stop orders |
| `internal/simulation`, `internal/pricing` | The agents, the loop that runs them, and what securities are worth |
| `internal/contracts`, `internal/clock` | Expiry of futures and options, the market clock |
| `internal/service` | Bank orders, reservations, market data, clean-up of old rows |
| `internal/protocol` | Exchange protocol: REST, WebSocket, settlement between systems |
| `internal/external` | Agents that trade on other exchanges |
| `internal/handler`, `internal/middleware` | Routes, API keys, rate limit |
| `internal/repository`, `internal/model`, `internal/cache`, `internal/influx` | Databases, tables and cache |
| `internal/seed` | Exchanges, companies, agents and history for the first start |

## Run it

You need Docker with Compose, `make` and `openssl`.

```bash
make env                      # writes .env with random secrets
docker compose up -d --build
docker compose logs -f simulator
```

The API answers at `http://localhost:9090` right away. The first start also creates the market and 30 days of price history, which takes one to four minutes; trading begins after the log line `simulation loop started`.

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

To run the Go program outside Docker (Go 1.27), start only the databases. The addresses in `.env` already match them:

```bash
docker compose up -d --wait postgres influxdb redis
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
| `REDIS_PASSWORD` | Password of the cache | with `REDIS_ADDR` | none, generate the same way |
| `REDIS_ADDR` | Address of the cache; empty runs without one | no | empty |
| `DB_HOST`, `DB_PORT` | PostgreSQL address | no | `localhost`, `5432` |
| `DB_USER`, `DB_NAME` | PostgreSQL user and database | no | `simulator`, `market_simulator` |
| `INFLUX_URL` | InfluxDB address | no | `http://localhost:8086` |
| `INFLUX_ORG`, `INFLUX_BUCKET` | Where prices are stored in InfluxDB | no | `market-sim`, `market-data` |
| `HTTP_PORT` | Port of the API | no | `8080` |
| `SELF_BASE_URL` | Address at which other exchanges reach this service. They deliver there what agents buy | no | `http://localhost:9090` |
| `SIMULATION_TICK_SECONDS` | Time between two rounds of trading | no | `15` |
| `RESERVATION_TTL_SECONDS` | How long a reservation is held | no | `30` |
| `SETTLEMENT_TIMEOUT_SECONDS` | How long a client has to pay or deliver, at least 15 | no | `60` |
| `RATE_LIMIT_PER_MINUTE` | REST requests per minute for each bank, and for each address without a bank key | no | `600` |
| `ALLOW_PRIVATE_CALLBACKS` | Let the simulator call banks on private and loopback addresses; for local development only | no | `false` |
| `AGENT_ORDER_TTL_SECONDS` | When an agent's unfilled order is cancelled; institutions wait 12 times as long | no | `300` |
| `EXCHANGE_HOURS_ENABLED` | Trade only during each exchange's opening hours | no | `false` |
| `MARKET_CLOCK_SPEED` | Market seconds per real second, 1 to 86400, see [Market time](#market-time) | no | `1` |
| `RETENTION_DAYS` | Real days to keep finished orders, reservations and trades of banks. What agents do among themselves is kept for a day; 0 keeps both for ever | no | `30` |
| `SEED_STOCK_COUNT`, `SEED_AGENT_COUNT` | Size of the market, first start | no | `200`, `100` |
| `SEED_FUTURES_COUNT`, `SEED_OPTION_STOCKS` | Futures contracts, and stocks that have options, first start | no | `34`, `30` |
| `SEED_HISTORY_DAYS` | Days of invented price history | no | `30` |
| `API_PORT`, `POSTGRES_PORT`, `INFLUX_PORT`, `REDIS_PORT` | Ports that Compose publishes; all but the first only to this computer | no | `9090`, `5450`, `8086`, `6380` |

Defaults are those of the program. `.env.example` sets values that fit the published ports, and the cache. The databases store their passwords on first start, so changing one in `.env` later needs `docker compose down -v`, which deletes the data. `EXCHANGE_HOURS_ENABLED` and the tick length are first values only; the admin API can change them while running.

PostgreSQL stays on version 16, which is supported until November 2028. A volume belongs to one major version. To move to another one, export the data with `pg_dump`, change the image, start with an empty volume and import it.

## How the simulation works

Each tick, about a fifth of the agents look at the market and place orders:

| Agent | Share | Behaviour |
|---|---|---|
| Market maker | 20% | Keeps a buy and a sell order in the book around what it thinks the security is worth, and renews them when they are filled; the gap widens when prices swing |
| Day trader | 30% | Follows the direction of the last 5 to 10 prices with small orders and sells before the exchange closes |
| Institution | 20% | Acts rarely, with large orders, usually against the trend |
| Trend follower | 30% | Trades when the 10-price average moves away from the 30-price average |

The simulator moves a hidden fair value for every security: a random walk for stocks, commodities and currencies, the term of the contract for futures, and Black-Scholes for options. Market makers quote around it. The price that everyone sees is the middle between the best buy and sell order, so any order that changes the book can move it.

An order is matched against the best price on the other side, and among equal prices against the oldest order. The trade happens at the price of the order that was already waiting. In one database transaction the engine stores the trade, moves cash and units and releases what was locked. Right after it, the listing gets its new price and volume and the feed announces the trade.

An agent never trades with itself. If its new order would meet an older one of its own, the older one is cancelled. Orders that come back to the book, because a reservation ended or a settlement failed, are matched again. The best buy price in a book is therefore always below the best sell price.

Agents cannot spend cash or sell units they do not have: a limit order locks its cost or its units until it is filled or cancelled. Trades between agents therefore never create or destroy money. Banks are the exception, because their accounts live in their own systems. `GET /api/admin/conservation-check` compares the agents' cash and units with what should be there.

Agents with much cash buy more and those with little sell more. This slows down the drift of the cash towards a few agents, but does not stop it.

### Market time

Trading days, expiry dates and opening hours follow the market clock. It starts with the real time and runs `MARKET_CLOCK_SPEED` times as fast; with 1440 a day lasts one minute. It never runs backwards, and after a restart it goes on from where it was. At midnight UTC of this clock the daily volume, high and low start again and the day's prices are stored. Futures and options that reach their settlement date roll over: open orders are cancelled, a new contract of the same kind is listed, and the agents hold the same number of units of the new one. No cash is paid, so the totals of cash and units stay as they are. A bank keeps its own books and has to do the same with what it holds; the old listing then has an `expired_at` and cannot be traded. Timeouts of reservations, settlements and orders always use real time.

With `EXCHANGE_HOURS_ENABLED` agents trade on an exchange only from Monday to Friday during its local opening hours, and currency pairs around the clock on those days. Without it everything is traded all the time. Clients can always place orders.

## API

Full reference: [REST API](docs/REST_API.md) and [exchange protocol](docs/PROTOCOL.md). The responses below are from a real run.

| | |
|---|---|
| `POST /api/banks/register` | Create a client and its API key; needs `X-Admin-Key` |
| `GET /api/market/listings`, `/stocks`, `/futures`, `/forex`, `/options`, `/exchanges` | Market data |
| `GET /api/market/listings/:id/history?interval=1h` | Candles from 1 minute to 1 day |
| `GET /exchanges/:id/protocol/listings/:listing_id/orderbook` | Order book |
| `POST /exchanges/:id/protocol/reserve`, then `/reserve/:id/confirm` or `/cancel` | Two-step trading, see below |
| `POST`, `GET`, `DELETE /exchanges/:id/protocol/orders` | Orders that wait in the book, and the list of your own |
| `WS /exchanges/:id/protocol/ws` | All protocol calls plus live events |
| `/api/admin/...` | Speed, opening hours, statistics; needs `X-Admin-Key` |

A market order for 3 units:

```bash
curl -X POST -H "X-API-Key: $KEY" localhost:9090/exchanges/6/protocol/orders \
  -d '{"ticker":"NTWK","direction":"buy","order_type":"market","quantity":3,"client_reference":"readme-1"}'
```

```json
{"data":{"order_id":8,"client_reference":"readme-1","status":"filled","direction":"buy","order_type":"market","ticker":"NTWK","listing_id":12,"quantity":3,"filled_quantity":3,"remaining_quantity":0,"fills":[{"price":"581.30304618","quantity":3,"total_cost":"1743.90913854","filled_at":"2026-12-23T20:19:16.170681Z"}],"total_filled_cost":"1743.91","securities_delta":"+3","cost_delta":"-1743.91"}}
```

### Reserve, confirm, pay

A reservation holds a price for 30 seconds. After the client confirms, the simulator delivers the stock to the client's `callback_url` and waits up to 60 seconds for the payment. Only then is the trade made. If the delivery fails or the payment does not arrive, the reserved orders go back to the book and the client receives a reversal.

To try it, let a small Python program play the client's server. It accepts and prints everything. The simulator has to be allowed to call your computer first:

```bash
ALLOW_PRIVATE_CALLBACKS=true docker compose up -d   # restarts the simulator with this setting
python3 -u -c '
from http.server import *
class Client(BaseHTTPRequestHandler):
    def do_POST(self):
        print(self.path, self.rfile.read(int(self.headers["Content-Length"])).decode())
        self.send_response(200); self.end_headers()
    def log_message(self, *args): pass
HTTPServer(("", 9292), Client).serve_forever()' &
export API=localhost:9090/exchanges/6/protocol
curl -X POST -H "X-API-Key: $KEY" $API/reserve -d '{"ticker":"NTWK","direction":"buy","quantity":5}'
```

```json
{"data":{"reservation_id":1,"direction":"buy","ticker":"NTWK","listing_id":12,"quantity":5,"price":"581.30304618","total_cost":"2906.5152309","expires_at":"2026-12-23T20:19:44.077207054Z","matches":[{"price":"581.30304618","quantity":5}],"securities_delta":"+5","cost_delta":"-2906.52"}}
```

If the answer is `insufficient_quantity`, nobody is selling that many units at the moment; try again after a few ticks. Confirm with the `reservation_id` and pay the `total_cost` from your own response:

```bash
export ID=1 COST=2906.5152309
curl -X POST -H "X-API-Key: $KEY" $API/reserve/$ID/confirm -d '{"callback_url":"http://host.docker.internal:9292"}'
curl -X POST -H "X-API-Key: $KEY" $API/receive-payment \
  -d "{\"reservation_id\":$ID,\"amount\":\"$COST\",\"currency\":\"USD\",\"type\":\"payment\"}"
curl -H "X-API-Key: $KEY" $API/reserve/$ID   # "status":"confirmed"
```

After the confirmation the Python program prints the delivery:

```
/receive-stock {"reservation_id":1,"order_id":null,"settlement_id":1,"ticker":"NTWK","quantity":5,"price":"581.30304618","total_cost":"2906.5152309","type":"delivery"}
```

If you do not pay within 60 seconds, the same message arrives with `"type":"reversal"`, and the reservation is `cancelled`. An order with a `callback_url` is settled in the same way after each fill.

### Two simulators that trade with each other

The agents of one simulator can buy and sell on the exchanges of another one. This starts a second copy next to the first:

```bash
export ALLOW_PRIVATE_CALLBACKS=true
SELF_BASE_URL=http://host.docker.internal:9090 docker compose up -d
API_PORT=9190 POSTGRES_PORT=5451 INFLUX_PORT=8087 REDIS_PORT=6381 \
  SELF_BASE_URL=http://host.docker.internal:9190 docker compose -p market-b up -d --build
```

When the log of the second one (`docker compose -p market-b logs -f simulator`) says that the simulation loop has started, create an account there and give it to the first one:

```bash
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9190/api/banks/register -d '{"name":"Simulator A"}'
export B_KEY=ms_...           # api_key from the response
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/admin/exchanges/add-external -d "{\"name\":\"Simulator B\",
  \"base_url\":\"http://host.docker.internal:9190/exchanges/6/protocol\",
  \"websocket_url\":\"ws://host.docker.internal:9190/exchanges/6/protocol/ws\", \"protocol_key\":\"$B_KEY\"}"
curl -X POST -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/admin/agent-external-trading -d '{"buy_enabled":true,"sell_enabled":true}'
curl -H "X-Admin-Key: $ADMIN_KEY" localhost:9090/api/admin/stats   # external_trades_settled grows after some ticks
```

The other direction works the same way with the ports exchanged. `docker compose -p market-b down -v` removes the second copy.

### Live feed

After authenticating and subscribing with the first two messages:

```
> {"id":1,"method":"authenticate","params":{"protocol_key":"ms_..."}}
< {"id":1,"result":{"bank_id":1,"status":"authenticated"}}
> {"id":2,"method":"subscribe","params":{"channels":["trade","price_update"],"tickers":["*"]}}
< {"event":"trade","data":{"executed_at":"2026-12-23T20:20:36.406387134Z","listing_id":380,"price":"256.24775564","quantity":4,"ticker":"DLVX"}}
```

A connection receives the events of its own exchange. In a test run with 5-second ticks, subscribed to everything on one exchange, it delivered 27 trades, 50 price changes and 363 changes of order books in a minute; about 1,400 trades happened on all exchanges in that time.

## Tests

```bash
make test                     # go test -race ./...
```

The tests need no services: they use SQLite in memory. They cover matching order, partial fills, stop and all-or-none orders, conservation of cash and units under random and concurrent trading, reservations, settlement and its failures, the WebSocket protocol, expiry, the trading day, the cache, clean-up, access rights, rate limits, blocked callback addresses and each agent's strategy. Two complete simulators trade with each other over real HTTP and WebSocket connections, also with lost answers and failing partners. Random sources are seeded.

SQLite has no exact decimal type, so the suite can also run on PostgreSQL. Each test gets its own schema and removes it afterwards:

```bash
docker compose up -d --wait postgres
docker compose exec postgres createdb -U simulator simtest
TEST_POSTGRES_DSN="host=localhost port=5450 user=simulator password=$(sed -n 's/^DB_PASSWORD=//p' .env) dbname=simtest sslmode=disable" go test ./...
```

## Design choices

- **One lock per listing.** Orders for the same listing are matched one after another, orders for different listings at the same time. This is simple and keeps price-time priority, but it works only while a single copy of the service runs.
- **The order book lives in PostgreSQL**, not in memory. Every trade is saved before anyone hears of it, and a restart continues where the market stopped. An in-memory book would be much faster.
- **No trade before payment.** A confirmed reservation keeps its orders locked until stock and money have changed hands, so a failed settlement only has to unlock them. An order in the book trades at once; what agents receive from it stays locked until the settlement ends, so it can always be taken back.
- **A lost answer does no harm.** Settlement messages have a number and are booked once, however often they arrive. An order with a `client_reference` is placed once, however often it is sent. A reservation has no such reference; if its answer is lost, it ends by itself after 30 seconds. As a client, the simulator asks for the state before it acts again.
- **Order sizes have limits**: 1,000,000 units, a price of 1,000,000 and a value of 1,000,000,000. They are far below what the columns hold, so sums over many orders fit too.
- **The cache may fail.** It is filled from PostgreSQL and emptied on every change. Without it everything works, only slower.
- **Addresses from clients are checked when connecting**, after the name was looked up, so a DNS entry that points to an internal address does not get past the check.
- **Decimals for money** (`numeric` columns and `shopspring/decimal`), never floating point. Only the price history uses floats.
- **Trades are announced from one place.** Agents, bank orders, triggered stops and confirmed reservations all go through the engine, so the feed and the price cannot miss any of them.

## Known limits

- There is no TLS. Put a reverse proxy in front of the service before you open it to a network you do not trust. All clients behind the proxy then count as one address for the rate limit; limits per bank still work.
- Request counts are kept in memory and start again when the service restarts. Messages on an open WebSocket are not limited.
- Only banks have hashed keys. The keys the simulator itself uses to call other exchanges are stored as they are, because it has to send them.
- A client that confirms and does not pay blocks the reserved orders until the deadline.
- A reversal that a client does not accept is given up after 20 attempts, about 12 hours. An external exchange that does not answer for 24 hours is given up too, and the agent gets its cash or units back. If the other side booked the trade, the two systems then disagree.
- Order fill messages to a `callback_url` are sent once. The settlement messages and `GET /orders/:id` do not depend on them.
- Agents sell on an external exchange only what they bought there. Units cannot be moved between exchanges.
- All prices are in one currency. Exchanges have a currency, but nothing is converted.
- Finished orders, reservations and trades of banks are deleted after `RETENTION_DAYS`, trades between agents after a day, agents' orders that never traded after an hour, and price history after 90 days. Daily prices, settled contracts and external exchanges are kept.
- The service needs disk space even if nobody uses it. With the default settings PostgreSQL grows by about 0.7 GB in the first day and then stays near that size, plus up to 1 GB for its log files. The price history starts with 0.35 GB and grows by about 80 MB a day, which makes 7 to 8 GB after 90 days. These figures are calculated from a run of two hours. With `RETENTION_DAYS=0` or shorter ticks it is more.
- With a very fast market clock and many listings, a tick can take longer than its interval. The next one then starts late.

## Credits

Built by Luka Savic for a university software engineering project. The student teams of the course wrote the banking applications that it was made for; none of their code is in this repository.
