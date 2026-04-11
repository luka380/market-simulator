package config

import (
	"fmt"
	"os"
	"strconv"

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

	RedisAddr string

	HTTPPort string

	SimulationTickSeconds int
	ReservationTTLSeconds int
	ExchangeHoursEnabled  bool
	AgentOrderTTLSeconds  int

	SeedStockCount   int
	SeedFuturesCount int
	SeedAgentCount   int
	SeedHistoryDays  int

	SelfBaseURL string
}

func Load() *Config {
	_ = godotenv.Load()

	return &Config{
		DBHost:     envOrDefault("DB_HOST", "localhost"),
		DBPort:     envOrDefault("DB_PORT", "5432"),
		DBUser:     envOrDefault("DB_USER", "simulator"),
		DBPassword: envOrDefault("DB_PASSWORD", "REMOVED_DB_PASSWORD"),
		DBName:     envOrDefault("DB_NAME", "market_simulator"),

		InfluxURL:    envOrDefault("INFLUX_URL", "http://localhost:8086"),
		InfluxToken:  envOrDefault("INFLUX_TOKEN", "REMOVED_INFLUX_TOKEN"),
		InfluxOrg:    envOrDefault("INFLUX_ORG", "market-sim"),
		InfluxBucket: envOrDefault("INFLUX_BUCKET", "market-data"),

		RedisAddr: envOrDefault("REDIS_ADDR", "localhost:6379"),
		HTTPPort:  envOrDefault("HTTP_PORT", "8080"),

		SimulationTickSeconds: envOrDefaultInt("SIMULATION_TICK_SECONDS", 15),
		ReservationTTLSeconds: envOrDefaultInt("RESERVATION_TTL_SECONDS", 30),
		ExchangeHoursEnabled:  envOrDefault("EXCHANGE_HOURS_ENABLED", "false") == "true",
		AgentOrderTTLSeconds:  envOrDefaultInt("AGENT_ORDER_TTL_SECONDS", 300),

		SeedStockCount:   envOrDefaultInt("SEED_STOCK_COUNT", 200),
		SeedFuturesCount: envOrDefaultInt("SEED_FUTURES_COUNT", 30),
		SeedAgentCount:   envOrDefaultInt("SEED_AGENT_COUNT", 100),
		SeedHistoryDays:  envOrDefaultInt("SEED_HISTORY_DAYS", 30),

		SelfBaseURL: envOrDefault("SELF_BASE_URL", "http://localhost:9090"),
	}
}

func (c *Config) DSN() string {
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		c.DBHost, c.DBPort, c.DBUser, c.DBPassword, c.DBName)
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envOrDefaultInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}
