#!/usr/bin/env bash
# Wipes Kafka topics, Redis and the operational Postgres tables so a benchmark
# or test starts from a known-empty state. Native-infra defaults; override with
# KAFKA_BROKERS / REDIS_ADDR / POSTGRES_URL.
set -euo pipefail
cd "$(dirname "$0")/.."
PSQL="$(brew --prefix 2>/dev/null)/opt/postgresql@18/bin/psql"
[ -x "$PSQL" ] || PSQL=psql
go build -o bin/topics ./cmd/topics
bin/topics -reset
REDIS_PORT="${REDIS_PORT:-56379}"
redis-cli -p "$REDIS_PORT" flushall >/dev/null
"$PSQL" -q "${POSTGRES_URL:-postgres://fleet@127.0.0.1:55432/fleet}" \
  -c "TRUNCATE incidents, telemetry_samples, battery_health, trips" || true
