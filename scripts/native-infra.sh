#!/usr/bin/env bash
# Starts Kafka (KRaft), Redis and Postgres+pgvector natively (Homebrew) for
# development and benchmarking on machines without Docker.
# Usage: scripts/native-infra.sh start|stop|status
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
D="$ROOT/.data"
BREW="$(brew --prefix)"
PG="$BREW/opt/postgresql@18/bin"
KAFKA_BIN="$BREW/opt/kafka/bin"
mkdir -p "$D"/{kafka,redis,pg,logs}

start() {
  # Postgres
  if [ ! -f "$D/pg/PG_VERSION" ]; then
    "$PG/initdb" -D "$D/pg" -U fleet --auth=trust >/dev/null
  fi
  if ! "$PG/pg_isready" -q -p 55432; then
    "$PG/pg_ctl" -D "$D/pg" -o "-p 55432 -c max_connections=200 -c fsync=off" -l "$D/logs/pg.log" start >/dev/null
  fi
  until "$PG/pg_isready" -q -p 55432; do sleep 0.3; done
  "$PG/psql" -p 55432 -U fleet -d postgres -tc "SELECT 1 FROM pg_database WHERE datname='fleet'" | grep -q 1 \
    || "$PG/createdb" -p 55432 -U fleet fleet
  # Redis
  if ! redis-cli -p 56379 ping >/dev/null 2>&1; then
    redis-server --port 56379 --dir "$D/redis" --save "" --appendonly no --daemonize yes \
      --logfile "$D/logs/redis.log" >/dev/null
  fi
  # Kafka (KRaft, single node)
  cat > "$D/kafka/server.properties" <<P
process.roles=broker,controller
node.id=1
controller.quorum.voters=1@127.0.0.1:59093
listeners=PLAINTEXT://127.0.0.1:59092,CONTROLLER://127.0.0.1:59093
advertised.listeners=PLAINTEXT://127.0.0.1:59092
controller.listener.names=CONTROLLER
inter.broker.listener.name=PLAINTEXT
listener.security.protocol.map=CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT
log.dirs=$D/kafka/logs
num.partitions=12
offsets.topic.replication.factor=1
transaction.state.log.replication.factor=1
transaction.state.log.min.isr=1
group.initial.rebalance.delay.ms=0
auto.create.topics.enable=false
log.retention.hours=24
P
  if [ ! -f "$D/kafka/logs/meta.properties" ]; then
    "$KAFKA_BIN/kafka-storage" format -t "$("$KAFKA_BIN/kafka-storage" random-uuid)" \
      -c "$D/kafka/server.properties" >/dev/null
  fi
  if ! lsof -iTCP:59092 -sTCP:LISTEN >/dev/null 2>&1; then
    nohup "$KAFKA_BIN/kafka-server-start" "$D/kafka/server.properties" >"$D/logs/kafka.log" 2>&1 &
    echo $! > "$D/kafka/pid"
    for _ in $(seq 1 60); do lsof -iTCP:59092 -sTCP:LISTEN >/dev/null 2>&1 && break; sleep 1; done
  fi
  status
}
stop() {
  "$PG/pg_ctl" -D "$D/pg" stop >/dev/null 2>&1 || true
  redis-cli -p 56379 shutdown nosave >/dev/null 2>&1 || true
  [ -f "$D/kafka/pid" ] && kill "$(cat "$D/kafka/pid")" 2>/dev/null || true
}
status() {
  "$PG/pg_isready" -p 55432 || true
  redis-cli -p 56379 ping || true
  lsof -iTCP:59092 -sTCP:LISTEN >/dev/null 2>&1 && echo "kafka: listening on 59092" || echo "kafka: down"
}
"${1:-status}"
