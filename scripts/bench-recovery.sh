#!/usr/bin/env bash
# Kill -9 the processor mid-stream, restart it, and measure (a) time until the
# consumer has caught up and (b) events lost, by reconciling per-vehicle
# sequence numbers. Requires native infra (scripts/native-infra.sh start).
set -euo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_URL=${POSTGRES_URL:-postgres://fleet@127.0.0.1:55432/fleet?sslmode=disable}
OUT=bench/results; mkdir -p $OUT bin
go build -o bin/ ./cmd/processor ./cmd/simulator ./cmd/bench ./cmd/migrate ./cmd/topics
scripts/reset-state.sh >/dev/null; ./bin/migrate >/dev/null; ./bin/topics >/dev/null
BASE=1000000; DOWN=${DOWN:-5}
./bin/processor -id r1 -ops :9100 >/dev/null 2>&1 & P=$!
sleep 3
./bin/simulator -vehicles 10000 -report-every 200ms -seq-base $BASE -duration 45s -admin :8090 >$OUT/recovery-sim.log 2>&1 & S=$!
sleep 15
processed() { curl -s localhost:9100/debug/stats | sed -E 's/.*"processed":([0-9]+).*/\1/'; }
before=$(processed); kill -9 $P; tkill=$(python3 -c 'import time;print(time.time())')
sleep $DOWN
./bin/processor -id r1 -ops :9100 >/dev/null 2>&1 & P=$!
trestart=$(python3 -c 'import time;print(time.time())')
# Catch-up: poll backlog = emitted - applied (from the Redis read model) until
# it is back under ~0.5s of production (25k events) while the simulator runs.
lag() { e=$(curl -s localhost:8090/stats | sed -E 's/.*"emitted":([0-9]+).*/\1/')
  a=$(./bin/bench verify -seq-base $BASE -emitted 0 | sed -nE 's/.*"highest_seq_sum": ([0-9]+).*/\1/p'); echo $(( e - a )); }
peak=0; tdrain=""
while kill -0 $S 2>/dev/null; do
  l=$(lag); [ "$l" -gt "$peak" ] && peak=$l
  if [ -z "$tdrain" ] && [ "$l" -lt 25000 ]; then tdrain=$(python3 -c 'import time;print(time.time())'); fi
  sleep 1
done
wait $S || true
[ -z "$tdrain" ] && tdrain=$(python3 -c 'import time;print(time.time())')
EMIT=$(grep -oE 'done: emitted=[0-9]+' $OUT/recovery-sim.log | grep -oE '[0-9]+$')
sleep 5
./bin/bench verify -seq-base $BASE -emitted $EMIT -out $OUT/recovery-verify.json
python3 - <<PY | tee $OUT/recovery-timing.json
import json
print(json.dumps({"processor_down_s": $DOWN, "processed_before_kill": $before,
 "peak_backlog_events": $peak, "restart_to_caught_up_s": round($tdrain-$trestart,1)}, indent=2))
PY
kill $P 2>/dev/null || true
