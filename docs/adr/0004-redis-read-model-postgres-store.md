# ADR 0004: Redis for live state, PostgreSQL for history

**Status:** accepted

## Context
The dashboard and dispatcher need the latest state of 10k+ vehicles at low
latency. Incidents, trips, audit records and the knowledge base need durability
and queries.

## Decision
The processor writes the latest state of each vehicle to Redis (one JSON
value per vehicle under `veh:<id>`, plus a geo index) on every batch. PostgreSQL receives incidents, trips,
health records and a 1-in-30 telemetry sample (configurable). Each API
process also keeps an in-memory view fed from Kafka, and warm-starts from Redis.

## Consequences
* Reads never touch PostgreSQL on the hot path.
* Redis holds no history; it can be wiped and rebuilt from the log
  (`replay rewind -clear-state`).
* Persisting only a sample of raw telemetry keeps Postgres write volume low at
  the cost of fine-grained history; full-rate history lives in Kafka for its
  retention window (24 h in the compose file).
* An API instance that restarts rebuilds its view from Redis and tails the log.
  Its consumer group is unique per process start, because a restarted API
  waiting for the old group member to time out left its view empty (found while
  benchmarking).
