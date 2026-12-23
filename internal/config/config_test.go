package config

import (
	"net/url"
	"strings"
	"testing"
)

var secrets = []string{"DB_PASSWORD", "INFLUX_TOKEN", "ADMIN_API_KEY"}

func setSecrets(t *testing.T) {
	for _, key := range secrets {
		t.Setenv(key, "value-of-"+key)
	}
}

func TestMissingSecretsAreAllNamed(t *testing.T) {
	for _, key := range secrets {
		t.Setenv(key, "")
	}
	_, err := Load()
	if err == nil {
		t.Fatal("configuration without secrets was accepted")
	}
	for _, key := range secrets {
		if !strings.Contains(err.Error(), key+" is required") {
			t.Errorf("error does not name %s: %v", key, err)
		}
	}
}

func TestInvalidValuesAreRejected(t *testing.T) {
	for key, value := range map[string]string{
		"SIMULATION_TICK_SECONDS":    "0",
		"RESERVATION_TTL_SECONDS":    "soon",
		"EXCHANGE_HOURS_ENABLED":     "maybe",
		"ALLOW_PRIVATE_CALLBACKS":    "10.0.0.0/8",
		"RATE_LIMIT_PER_MINUTE":      "0",
		"SETTLEMENT_TIMEOUT_SECONDS": "14",
		"MARKET_CLOCK_SPEED":         "86401",
		"RETENTION_DAYS":             "-1",
		"SEED_FUTURES_COUNT":         "205",
		"REDIS_ADDR":                 "localhost:6379", // without a password
	} {
		t.Run(key, func(t *testing.T) {
			setSecrets(t)
			t.Setenv(key, value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%s: got error %v", key, value, err)
			}
		})
	}
}

func TestDefaultsAndDSNEscaping(t *testing.T) {
	setSecrets(t)
	const password = `p@ss w/rd#'1`
	t.Setenv("DB_PASSWORD", password)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SimulationTickSeconds != 15 || cfg.ExchangeHoursEnabled || cfg.AllowPrivateCallbacks || cfg.RateLimitPerMinute != 600 || cfg.SettlementTimeoutSeconds != 60 {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	dsn, err := url.Parse(cfg.DSN())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := dsn.User.Password(); got != password {
		t.Error("password does not survive the connection URL")
	}
}
