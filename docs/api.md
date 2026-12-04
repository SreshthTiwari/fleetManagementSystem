# API reference

The machine-readable spec is `api/openapi.yaml`, also served at
`GET /openapi.yaml`. gRPC definitions are in `proto/fleet/v1/fleet.proto`.

## Authentication

`Authorization: Bearer <token>`. Tokens and roles come from the `API_TOKENS`
environment variable, formatted `role:token,role:token`. The compose file
defaults to:

```
operator:dev-operator,agent:dev-agent,viewer:dev-viewer
```

These are development defaults. Change them for any shared deployment. If
`API_TOKENS` is empty the API logs a warning and disables authentication,
treating every caller as an operator.

| Role | May |
|---|---|
| `viewer` | read everything |
| `agent` | read, and propose actions (never approve) |
| `operator` | everything: create and cancel trips, acknowledge incidents, approve or reject actions |

WebSocket clients, which cannot set headers, pass `?token=`.

## REST (`:8080`)

| Method and path | Role | Purpose |
|---|---|---|
| `GET /healthz` | none | liveness |
| `GET /api/v1/fleet/summary` | any | counts by status, average battery, open incidents |
| `GET /api/v1/vehicles` | any | list; query `status`, `limit`, `offset` |
| `GET /api/v1/vehicles/{id}` | any | one vehicle |
| `GET /api/v1/vehicles/{id}/telemetry` | any | sampled history from PostgreSQL |
| `GET /api/v1/vehicles/{id}/trips` | any | trips for a vehicle |
| `GET /api/v1/incidents` | any | list; query `status`, `kind`, `vehicle_id`, `min_severity`, `limit` |
| `GET /api/v1/incidents/{id}` | any | one incident with evidence |
| `POST /api/v1/incidents/{id}/ack` | operator | acknowledge |
| `GET /api/v1/trips`, `GET /api/v1/trips/{id}` | any | trips |
| `POST /api/v1/trips` | operator | request a ride (see below) |
| `POST /api/v1/trips/{id}/cancel` | operator | cancel before pickup |
| `GET /api/v1/actions` | any | proposed actions |
| `POST /api/v1/actions` | operator, agent | propose `force_charge`, `return_to_depot`, `resume` or `cancel_trip` |
| `POST /api/v1/actions/{id}/approve`, `.../reject` | operator | decide; the proposer cannot approve its own |
| `GET /api/v1/system` | any | events/s, consumer lag, latency, dispatch latency |
| `GET /api/v1/battery/worst`, `/stats/incidents`, `/stats/trips` | any | aggregates |

Errors are `{"error": "..."}` with 400 (bad input), 401, 403, 404, 409
(no vehicle available, or a conflict), or 503 (a dependency is down).

### Request a ride

```sh
curl -X POST localhost:8080/api/v1/trips \
  -H 'Authorization: Bearer dev-operator' \
  -H 'Idempotency-Key: order-1234' \
  -H 'Content-Type: application/json' \
  -d '{"pickup_lat":37.76,"pickup_lon":-122.43,"drop_lat":37.77,"drop_lon":-122.42}'
```

`201` with the trip (status `assigned`, `vehicle_id`, `eta_pickup_s`) or `409` when
no suitable vehicle is within range. Repeating the request with the same
`Idempotency-Key` returns the original trip instead of dispatching again. A vehicle
is never assigned to two active trips (ADR 0003).

## WebSocket (`/ws`)

On connect the server sends a `snap` message holding every vehicle, then batches
of changes coalesced every 500 ms. Messages are JSON `{"t": <type>, "d": <data>}`.
Vehicles are compact arrays `[id, lat, lon, status, battery_pct, speed_kph,
heading_deg]`, sent in `snap` and in `v` (changed vehicles). Other types are
`sum` (fleet summary), `inc` (incident), `trip`, `action` and `sys` (pipeline
stats). A client that cannot keep up is disconnected.

## gRPC (`:9090`)

`FleetService`: `RequestRide`, `GetVehicle`, `ListVehicles`, `GetFleetSummary`
and the server-streaming `StreamIncidents`. The bearer token goes in the
`authorization` metadata.

## MCP (`:8100/mcp`, or `mcp -transport stdio`)

JSON-RPC 2.0 (`initialize`, `tools/list`, `tools/call`). When `MCP_TOKEN` is set,
the HTTP transport requires it as a bearer token (the compose file sets a
development default). Thirteen tools: `get_fleet_summary`, `list_vehicles`,
`get_vehicle`, `get_telemetry_history`, `get_diagnostics`, `get_battery_health`,
`list_incidents`, `get_incident`, `get_incident_stats`, `get_trip_history`,
`get_pipeline_health`, `search_knowledge`, and `propose_action`. Arguments are
checked against each tool's schema; invalid arguments return a tool result with
`isError: true` and the reason. Read tools run with the `agent` token, so they
cannot change vehicle state; `propose_action` only creates a pending action.

## Assistant (`:8200`)

`POST /v1/ask` with `{"question": "...", "history": [{"role": "user", "text": "..."}]}`
(`history` optional) returns a structured report (findings with
evidence ids, root causes, recommended actions, `insufficient_evidence`);
`?stream=1` streams progress as NDJSON. The request needs a bearer token from `API_TOKENS`;
the service is rate-limited per token and bounded in concurrency.
It returns `503` unless `ANTHROPIC_API_KEY` or `GEMINI_API_KEY` is set.

## Ops endpoints

Each service exposes `/metrics`, `/healthz` and `/debug/pprof/` on its ops port
(processor 9100, api 9101, assistant 9102). The processor also serves
`/debug/stats` and `/debug/latency`; the simulator's admin port (8090) serves
`/stats` and `POST /inject?vehicle=ID&fault=KIND&duration=2m` for fault
injection (`comm_loss`, `stuck`, `battery_fault`, `gps_glitch`, `overheat`).
