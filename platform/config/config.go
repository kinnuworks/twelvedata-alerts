// Package config reads the engine's settings from the environment.
package config

import (
	"os"
	"strconv"
)

// Config is every setting, with defaults that run locally.
type Config struct {
	Addr             string
	DBPath           string
	APIKey           string
	EvalToken        string
	RESTBase         string
	WSURL            string
	CreditsPerMinute int
	DailyWorkers     int
	LogLevel         string
}

// FromEnv reads the settings.
func FromEnv() Config {
	port := env("PORT", "8080")
	return Config{
		Addr:             env("ADDR", ":"+port),
		DBPath:           env("DB_PATH", "data/tripwire.db"),
		APIKey:           os.Getenv("TWELVEDATA_API_KEY"),
		EvalToken:        os.Getenv("EVAL_TOKEN"),
		RESTBase:         env("TWELVEDATA_REST_URL", "https://api.twelvedata.com"),
		WSURL:            env("TWELVEDATA_WS_URL", "wss://ws.twelvedata.com/v1/quotes/price"),
		CreditsPerMinute: envInt("CREDITS_PER_MINUTE", 610),
		DailyWorkers:     envInt("DAILY_WORKERS", 4),
		LogLevel:         env("LOG_LEVEL", "info"),
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return def
}
