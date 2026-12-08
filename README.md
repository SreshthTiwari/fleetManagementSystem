# Distributed Fleet Management System

A distributed fleet management platform built with Go and Apache Kafka to monitor autonomous vehicles, process real-time telemetry, coordinate ride assignments, and detect operational anomalies. Integrates an AI-powered assistant using MCP and RAG to investigate vehicle incidents, analyze fleet performance, and retrieve live system data.

**[Try the interactive demo](https://sreshthtiwari.github.io/fleetManagementSystem/)**

The demo is a static, backend-free build (so it can be hosted on GitHub Pages): a 400-vehicle fleet is simulated in the browser and the assistant is a scripted stand-in, not a language model. The numbers below come from the real Go/Kafka stack, not from the demo.

## Results

| | Result | Details |
|---|---|---|
| Ingest | 49.7K events/s sustained from 10,000 simulated vehicles, **9.4 ms p99** end to end, zero events lost | [benchmarks](docs/benchmarks.md) |
| Fault tolerance | `kill -9` of the processor under load: no data lost, backlog drained in 7.4 s | [benchmarks](docs/benchmarks.md) |
| Dispatch | Grid-indexed matcher 75x faster than a naive scan at 50K vehicles; no vehicle ever double-assigned under 64 concurrent clients | [benchmarks](docs/benchmarks.md) |
| Assistant | Retrieval raised diagnosis task pass from **21% to 82%** (32 scenarios, 3 runs each, no hallucinated ids) | [evaluation](docs/evaluation.md) |

## How it works

```
simulator → Kafka → processor → Redis (live state) + PostgreSQL/pgvector (history)
                                        ↓
                    API (REST, gRPC, WebSocket) → dashboard
                                        ↑
        assistant (tool-calling agent) → MCP server (13 tools)
```

Telemetry is keyed by vehicle id, so each car's events stay ordered. The processor is idempotent and batched, with a dead-letter queue for bad records. The assistant can only *propose* actions; a human approves them, and a proposer can never approve its own action. See [architecture](docs/architecture.md) and the [design decisions](docs/adr).

## Run it

```sh
docker compose up --build
```

Dashboard at http://localhost:3000 (sign in with token `dev-operator`). To enable the assistant, put `GEMINI_API_KEY` or `ANTHROPIC_API_KEY` in a `.env` file. Other ports, native (non-Docker) setup, and tests are in [docs/running.md](docs/running.md).

## Limits

- Benchmarks ran on one laptop (Apple M5) with everything on the same machine, one run per configuration.
- The assistant was evaluated with one small free-tier model (`gemini-3.5-flash-lite`) on synthetic scenarios written by the same author as the tools, so treat the percentages as directional, not as a claim about real-world accuracy. The `closed_book` baseline is only partly run.
- The full Docker stack has been run on arm64 only.

## More detail

[Architecture](docs/architecture.md) · [Benchmarks](docs/benchmarks.md) · [Evaluation](docs/evaluation.md) · [API](docs/api.md) · [Running and testing](docs/running.md)
