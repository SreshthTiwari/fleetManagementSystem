# Architecture

The distributed fleet management system is a set of small Go services connected by Kafka, with Redis as the
hot read model and PostgreSQL (with pgvector) as the durable store. Each
service is a single binary under `cmd/`.

## Data flow

```mermaid
flowchart LR
  SIM[simulator<br/>10k+ vehicles] -- telemetry, keyed by vehicle id --> T[(fleet.telemetry<br/>12 partitions)]
  T --> PROC[processor<br/>consumer group]
  PROC -- state --> R[(Redis<br/>veh:*, geo)]
  PROC -- incidents, samples, trips --> PG[(PostgreSQL + pgvector)]
  PROC -- incidents --> I[(fleet.incidents)]
  PROC -. poison records .-> D[(fleet.telemetry.dlq)]
  T --> API
  I --> API
  TR[(fleet.trips)] --> API
  SIM -- trip lifecycle --> TR
  API[api<br/>REST, gRPC, WebSocket] -- assign_trip, force_charge... --> C[(fleet.commands)]
  C --> SIM
  API <--> R
  API <--> PG
  WEB[dashboard<br/>React + canvas map] <-- REST / WS --> API
  MCP[mcp server<br/>13 tools] -- REST, agent token --> API
  MCP --> PG
  AS[assistant<br/>tool-calling agent] -- MCP --> MCP
  AS -- Messages API --> LLM((LLM))
  WEB -- NDJSON stream --> AS
  PROC & API & AS -. /metrics .-> PROM[Prometheus] --> GRAF[Grafana]
  PROC & API & AS -. OTLP spans .-> OTEL[OTel collector]
```

| Topic | Key | Partitions | Producer | Consumers |
|---|---|---|---|---|
| `fleet.telemetry` | vehicle id | 12 | simulator | processor (group `fleet-processor`), api (private group per process) |
| `fleet.trips` | vehicle id | 6 | simulator | processor, api |
| `fleet.incidents` | vehicle id | 6 | processor | api |
| `fleet.commands` | vehicle id | 6 | api | simulator |
| `fleet.telemetry.dlq` | vehicle id | 3 | processor | `replay dlq` |

Keying by vehicle id puts every sample of a vehicle on one partition, so
per-vehicle ordering holds while partitions are processed in parallel.

## Processing pipeline

For each poll of up to 5,000 records the processor:

1. groups records by partition and hydrates unseen vehicles from Redis, so a
   restart keeps its duplicate-detection state;
2. processes partitions concurrently (bounded worker pool); per vehicle it
   drops `(vehicle, seq)` replays, tracks sequence gaps, and runs the anomaly
   detectors (edge-triggered, with hysteresis);
3. flushes Redis, PostgreSQL and the incidents topic concurrently, retrying
   each with exponential backoff;
4. commits offsets only after all three succeed.

A sink that stays down therefore stalls the consumer instead of dropping data,
and the lag shows up in `fleet_consumer_lag_records`. Delivery is at-least-once;
the sinks are idempotent (see ADR 0002). Undecodable or invalid records go to
the DLQ with the reason, source topic, partition and offset in headers. A
separate sweeper declares `comm_failure` for vehicles that go silent; it is
suspended while the consumer is stalled, and a grace period applies on resume,
so a slow pipeline is not mistaken for dead vehicles.

## Dispatch

`POST /api/v1/trips` finds the lowest-cost idle vehicle (ETA plus a battery
penalty) and claims it in three layers: an in-process atomic claim, a Redis
`SET NX` with TTL, and a PostgreSQL partial unique index
(`one_active_trip_per_vehicle`). A lost claim at any layer excludes that
vehicle and retries the match. The assignment is published on
`fleet.commands`; the simulated vehicle drives to pickup, then drop-off, and
publishes trip events that release the claim. See ADR 0003.

## Control plane

* REST (Go 1.22 mux, OpenAPI at `/openapi.yaml`), gRPC (`proto/fleet/v1`), and a
  WebSocket hub: a snapshot on connect, then deltas coalesced every 500 ms; slow
  clients are dropped rather than allowed to back up the hub.
* Bearer-token RBAC with three roles: `operator`, `agent` (read, and propose
  actions), `viewer` (read-only).
* State-changing actions proposed through the API go to `pending_actions` and
  run only after an operator approves; every decision is written to `audit_log`.

## AI layer

* **RAG**: markdown runbooks and past incident write-ups are chunked and stored
  in `kb_chunks` (pgvector `hnsw` index plus a generated `tsvector`). Retrieval
  fuses vector and full-text rankings with reciprocal rank fusion (k=60).
* **MCP server**: 13 tools over stdio or HTTP (JSON-RPC 2.0). Arguments are
  validated against each tool's JSON schema before the backend is called; bad
  arguments come back as `isError` results the model can correct.
* **Assistant**: a tool-calling loop over the MCP client, ending in a forced
  `submit_report` tool call that yields structured output. A grounding check
  requires each finding to cite evidence ids that tool calls actually returned,
  with repair rounds when it does not. See ADR 0005.

## Observability

Prometheus scrapes `/metrics` on the processor, api and assistant. The Grafana
dashboard in `deploy/grafana/dashboards/pipeline.json` shows throughput,
consumer lag, sink latency, incident rates, dispatch latency and conflicts, and
end-to-end latency. Spans (dispatch request and match, processor batch and its
sinks) are exported over OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set, at 1%
head sampling by default (`FLEET_TRACE_RATIO`). The API injects `traceparent`
into command records; nothing downstream continues that trace yet.
