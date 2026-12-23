// Package config reads the service configuration from environment variables,
// after loading a .env file from the working directory if there is one.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	DBHost     string
	DBPort     string
	DBUser     string
	DBPassword string
	DBName     string

	InfluxURL    string
	InfluxToken  string
	InfluxOrg    string
	InfluxBucket string

	// RedisAddr is empty if there is no cache.
	RedisAddr     string
	RedisPassword string

	AdminAPIKey string

	HTTPPort string

	SimulationTickSeconds int
	ReservationTTLSeconds int
	// SettlementTimeoutSeconds is how long a settlement may take after a client
	// has confirmed.
	SettlementTimeoutSeconds int
	ExchangeHoursEnabled     bool
	AgentOrderTTLSeconds     int
	// MarketClockSpeed is how many seconds pass in the market per real second.
	MarketClockSpeed int

	SeedStockCount   int
	SeedFuturesCount int
	SeedOptionStocks int // how many stocks have options
	SeedAgentCount   int
	SeedHistoryDays  int

	// RetentionDays is how long finished orders, reservations and trades are kept.
	// Zero keeps them for ever.
	RetentionDays int

	SelfBaseURL string

	// AllowPrivateCallbacks permits calls to private and loopback addresses.
	AllowPrivateCallbacks bool
	// RateLimitPerMinute is how many requests a bank or address may send.
	RateLimitPerMinute int
}

// Load returns the configuration, or one error that lists every variable that
// is missing or invalid. Secrets have no default value.
func Load() (*Config, error) {
	_ = godotenv.Load()

	var r reader
	cfg := &Config{
		DBHost:     r.text("DB_HOST", "localhost"),
		DBPort:     r.text("DB_PORT", "5432"),
		DBUser:     r.text("DB_USER", "simulator"),
		DBPassword: r.secret("DB_PASSWORD"),
		DBName:     r.text("DB_NAME", "market_simulator"),

		InfluxURL:    r.text("INFLUX_URL", "http://localhost:8086"),
		InfluxToken:  r.secret("INFLUX_TOKEN"),
		InfluxOrg:    r.text("INFLUX_ORG", "market-sim"),
		InfluxBucket: r.text("INFLUX_BUCKET", "market-data"),

		RedisAddr:     r.text("REDIS_ADDR", ""),
		RedisPassword: r.text("REDIS_PASSWORD", ""),

		AdminAPIKey: r.secret("ADMIN_API_KEY"),

		HTTPPort: r.text("HTTP_PORT", "8080"),

		SimulationTickSeconds: r.positive("SIMULATION_TICK_SECONDS", 15),
		ReservationTTLSeconds: r.positive("RESERVATION_TTL_SECONDS", 30),
		// The call to the client alone may take 10 seconds.
		SettlementTimeoutSeconds: r.atLeast("SETTLEMENT_TIMEOUT_SECONDS", 15, 60),
		ExchangeHoursEnabled:     r.boolean("EXCHANGE_HOURS_ENABLED", false),
		AgentOrderTTLSeconds:     r.positive("AGENT_ORDER_TTL_SECONDS", 300),
		MarketClockSpeed:         r.between("MARKET_CLOCK_SPEED", 1, 86400, 1),

		SeedStockCount:   r.positive("SEED_STOCK_COUNT", 200),
		SeedFuturesCount: r.between("SEED_FUTURES_COUNT", 1, 204, 34),
		SeedOptionStocks: r.between("SEED_OPTION_STOCKS", 0, 1000, 30),
		SeedAgentCount:   r.positive("SEED_AGENT_COUNT", 100),
		SeedHistoryDays:  r.positive("SEED_HISTORY_DAYS", 30),
		RetentionDays:    r.between("RETENTION_DAYS", 0, 36500, 30),

		SelfBaseURL: r.text("SELF_BASE_URL", "http://localhost:9090"),

		AllowPrivateCallbacks: r.boolean("ALLOW_PRIVATE_CALLBACKS", false),
		RateLimitPerMinute:    r.positive("RATE_LIMIT_PER_MINUTE", 600),
	}
	if cfg.RedisAddr != "" && cfg.RedisPassword == "" {
		// Whoever can write to the cache can log in as any bank.
		r.problems = append(r.problems, "REDIS_PASSWORD is required with REDIS_ADDR")
	}
	if len(r.problems) > 0 {
		return nil, errors.New("invalid configuration (see .env.example): " + strings.Join(r.problems, "; "))
	}
	return cfg, nil
}

// DSN returns the PostgreSQL connection URL.
func (c *Config) DSN() string {
	return (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.DBUser, c.DBPassword),
		Host:     c.DBHost + ":" + c.DBPort,
		Path:     c.DBName,
		RawQuery: "sslmode=disable",
	}).String()
}

// reader reads variables and collects what is wrong with them. Messages name
// the variable but never repeat the value of a secret.
type reader struct{ problems []string }

func (r *reader) text(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func (r *reader) secret(key string) string {
	v := os.Getenv(key)
	if v == "" {
		r.problems = append(r.problems, key+" is required")
	}
	return v
}

func (r *reader) positive(key string, fallback int) int {
	return r.atLeast(key, 1, fallback)
}

func (r *reader) atLeast(key string, lowest, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	i, err := strconv.Atoi(v)
	if err != nil || i < lowest {
		r.problems = append(r.problems, fmt.Sprintf("%s must be a whole number of at least %d, not %q", key, lowest, v))
	}
	return i
}

func (r *reader) between(key string, lowest, highest, fallback int) int {
	i := r.atLeast(key, lowest, fallback)
	if i > highest {
		r.problems = append(r.problems, fmt.Sprintf("%s must not be more than %d", key, highest))
	}
	return i
}

func (r *reader) boolean(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.problems = append(r.problems, fmt.Sprintf("%s must be true or false, not %q", key, v))
	}
	return b
}
