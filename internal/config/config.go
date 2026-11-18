// Package config reads service configuration from the environment.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

func Str(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func Int(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func Dur(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func List(key, def string) []string {
	return strings.Split(Str(key, def), ",")
}

// Defaults match scripts/native-infra.sh; docker-compose overrides via env.
const (
	DefaultBrokers  = "127.0.0.1:59092"
	DefaultRedis    = "127.0.0.1:56379"
	DefaultPostgres = "postgres://fleet@127.0.0.1:55432/fleet?sslmode=disable"
)
