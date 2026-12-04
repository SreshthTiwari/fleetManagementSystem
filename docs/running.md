# Running and testing

## Docker Compose (one command)

```sh
docker compose up --build
```

| URL | What |
|---|---|
| http://localhost:3000 | dashboard (sign in with a token from `API_TOKENS`, for example `dev-operator`) |
| http://localhost:8080 | REST and WebSocket API, `/openapi.yaml` |
| localhost:9090 | gRPC |
| http://localhost:8100/mcp | MCP server over HTTP |
| http://localhost:3001 | Grafana (anonymous viewer), dashboard "FleetMind pipeline" |
| http://localhost:9091 | Prometheus |

Put `GEMINI_API_KEY` (free tier) or `ANTHROPIC_API_KEY` in a `.env` file (gitignored) to enable the assistant;
set `SIM_VEHICLES` and
`SIM_REPORT_EVERY` to change the load, and scale consumers with
`docker compose up --scale processor=4`.

**Verified:** the stack was built and started with Colima and Docker 29 on an
Apple M5 (arm64). All services came up, the API reported 10,000 vehicles, all
Prometheus targets were up, Grafana loaded the provisioned dashboard, and the
assistant answered a question through nginx. That first run exposed an OTel
collector image tag that would not execute and a telemetry setting newer
collectors reject; both are fixed. It has not been tested on x86-64, with
`--scale processor=N`, or under benchmark load.

## Native (what was actually exercised)

```sh
scripts/native-infra.sh start       # Kafka (KRaft) :59092, Redis :56379, Postgres :55432
go run ./cmd/migrate                # schema (including pgvector) and topics
go run ./cmd/processor &
API_TOKENS=operator:dev-operator,viewer:dev-viewer go run ./cmd/api &
go run ./cmd/simulator -vehicles 10000 &
cd web && npm install && npm run dev   # http://localhost:5173
```

`scripts/native-infra.sh` expects `kafka-server-start`, `redis-server` and a
PostgreSQL 18 with the pgvector extension to be installed (it was set up with Homebrew).

## Tests

```sh
go vet ./... && go test -race ./...                  # unit and concurrency tests
go test -race -tags integration ./...                # against the native infrastructure
scripts/e2e.sh                                       # full pipeline, real services
(cd web && npm test && npm run build)                # dashboard
```

`scripts/e2e.sh` checks authentication, idempotent ride requests, the trip
lifecycle through Kafka and the simulator, 40 concurrent requests with no shared
vehicle, and that an injected overheat becomes an incident.

## Operations

* Replay dead letters: `go run ./cmd/replay dlq -dry-run`, then without `-dry-run`
  (optionally `-reason-contains`). Records that still fail return to the DLQ.
* Rewind a stopped consumer group: `go run ./cmd/replay rewind -group fleet-processor
  -to 2026-12-03T10:00:00Z -clear-state`. Without `-clear-state` the processor
  skips samples it has already applied.
* Reset all local state: `scripts/reset-state.sh`.

## Known limitations

* The agent evaluation ran once on a small free-tier model; see `docs/evaluation.md`.
* The embedder is lexical, and the sanitizer misses paraphrased attacks.
* Benchmarks come from one machine with one broker and one run per setting.
* Traces are exported but not continued past Kafka: the simulator ignores the
  `traceparent` header on commands.
* The dashboard's tests cover its data logic; its rendering was not checked in a browser.
* The simulator is a model, not real vehicle data; its fault rates and battery
  model are assumptions.
