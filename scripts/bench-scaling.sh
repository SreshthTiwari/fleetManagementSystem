#!/usr/bin/env bash
# Processor capacity: preload a fixed backlog into Kafka with no consumer
# running, then start N processors in one consumer group and time the drain.
#   scripts/bench-scaling.sh            # runs the whole matrix
# Matrix rows: MODE INSTANCES CODEC
set -euo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_URL=${POSTGRES_URL:-postgres://fleet@127.0.0.1:55432/fleet?sslmode=disable}
OUT=bench/results; mkdir -p $OUT
go build -o bin/ ./cmd/processor ./cmd/simulator ./cmd/migrate ./cmd/topics
PIDS=""
cleanup() { kill $PIDS 2>/dev/null || true; wait 2>/dev/null || true; PIDS=""; }
trap cleanup EXIT
SECS=${SECS:-30}
echo '[]' > $OUT/scaling.json
run() {
  local mode=$1 n=$2 codec=$3
  scripts/reset-state.sh >/dev/null; ./bin/migrate >/dev/null 2>&1; ./bin/topics >/dev/null 2>&1
  ./bin/simulator -vehicles 10000 -report-every 200ms -codec $codec -duration ${SECS}s -no-commands >$OUT/.sim.log 2>&1
  local emitted; emitted=$(grep -oE 'done: emitted=[0-9]+' $OUT/.sim.log | grep -oE '[0-9]+$')
  local t0; t0=$(python3 -c 'import time;print(time.time())')
  PIDS=""
  for i in $(seq 1 $n); do
    ./bin/processor -id s$i -mode $mode -ops :$((9100+i)) >/dev/null 2>&1 & PIDS="$PIDS $!"
  done
  local done_=0
  for _ in $(seq 1 600); do
    sum=0
    for i in $(seq 1 $n); do
      p=$(curl -s localhost:$((9100+i))/debug/stats 2>/dev/null | sed -nE 's/.*"processed":([0-9]+).*/\1/p' || true)
      sum=$((sum + ${p:-0}))
    done
    [ "$sum" -ge "$emitted" ] && { done_=1; break; }
    sleep 0.5
  done
  local t1; t1=$(python3 -c 'import time;print(time.time())')
  cleanup
  python3 - <<PY
import json
f="$OUT/scaling.json"; r=json.load(open(f))
dt=$t1-$t0
r.append({"mode":"$mode","instances":$n,"codec":"$codec","backlog_events":$emitted,"drained":bool($done_),
          "drain_s":round(dt,1),"events_per_s":round($emitted/dt)})
json.dump(r,open(f,"w"),indent=1); print(r[-1])
PY
}
if [ $# -ge 3 ]; then run "$@"; exit; fi
run naive   1 json
run batched 1 json
run batched 2 json
run batched 4 json
run batched 1 bin
rm -f $OUT/.sim.log
