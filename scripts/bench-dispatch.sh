#!/usr/bin/env bash
# Dispatch under concurrent ride requests, naive vs grid matcher, with a live
# 10k-vehicle fleet. After each run PostgreSQL is checked for any vehicle with
# more than one active trip (must be 0).
set -euo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_URL=${POSTGRES_URL:-postgres://fleet@127.0.0.1:55432/fleet?sslmode=disable}
export API_TOKENS=${API_TOKENS:-operator:dev-operator,agent:dev-agent,viewer:dev-viewer}
OUT=bench/results; mkdir -p $OUT
if lsof -nP -iTCP:8080 -sTCP:LISTEN >/dev/null 2>&1; then echo "port 8080 busy: stop the running API first" >&2; exit 1; fi
cleanup() { kill ${S:-} ${A:-} ${P:-} 2>/dev/null || true; wait 2>/dev/null || true; }
trap cleanup EXIT
go build -o bin/ ./cmd/api ./cmd/processor ./cmd/simulator ./cmd/bench ./cmd/migrate ./cmd/topics
for M in naive grid; do
  scripts/reset-state.sh >/dev/null; ./bin/migrate >/dev/null; ./bin/topics >/dev/null
  ./bin/processor -id d1 -ops :9100 >/dev/null 2>&1 & P=$!
  ./bin/api -matcher $M >/dev/null 2>&1 & A=$!
  ./bin/simulator -vehicles 10000 -report-every 1s >/dev/null 2>&1 & S=$!
  for i in $(seq 1 90); do   # wait until the API view holds the whole fleet
    n=$(curl -s localhost:8080/api/v1/fleet/summary -H 'Authorization: Bearer dev-viewer' | sed -nE 's/.*"total":([0-9]+).*/\1/p' || true)
    [ "${n:-0}" -ge 9990 ] && break; sleep 1
  done
  sleep 3
  ./bin/bench dispatch -token dev-operator -concurrency 64 -duration 20s -out $OUT/dispatch-$M.json >/dev/null
  cleanup
  echo "== $M"; cat $OUT/dispatch-$M.json
done
