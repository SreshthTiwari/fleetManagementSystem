# FleetMind

A distributed fleet management platform built with Go and Apache Kafka to monitor autonomous vehicles, process real-time telemetry, coordinate ride assignments, and detect operational anomalies. Integrates an AI-powered assistant using MCP and RAG to investigate vehicle incidents, analyze fleet performance, and retrieve live system data.

## Try it in the browser

An interactive demo of the dashboard is published to GitHub Pages: `https://sreshthtiwari.github.io/fleetManagementSystem/` (after the repository is public and Pages is set to the "GitHub Actions" source).

It is a **static, backend-free build**: nothing here talks to Kafka or a database. A 400-vehicle fleet is simulated in the browser, and the assistant is a scripted stand-in, not a language model.

| Carried over from this repository | Simulated in the demo |
|---|---|
| Incident kinds and the battery-drain detector rule | The vehicles, their telemetry and the faults |
| Grid-indexed nearest-vehicle dispatch, with the 25% / 12% battery rules | The "events / s", "tick p99" and "dispatch p99" figures, which are measured in your browser tab, not on Kafka |
| The approval policy: the assistant can only propose, a human approves, and a proposer cannot approve its own action | The assistant's plan and wording: fixed templates, no model call |
| The runbook text the assistant cites (copied from `knowledge/docs`) | |

The throughput and latency figures quoted for the platform (49.7K events/s, 9.4 ms p99) come from `docs/benchmarks.md`, measured on the real Go/Kafka stack, not from the demo. The measured quality of the real assistant is in `docs/evaluation.md`.

Run it locally with `cd web && npm ci && npm run dev:demo`, or build it with `npm run build:demo` (output in `web/dist-demo`). The full stack is `docker compose up` (see `docs/running.md`).
