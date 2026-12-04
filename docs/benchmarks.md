# Benchmarks

Everything here was measured by the scripts in this repository, and the raw
output is committed under `bench/results/`. Nothing is estimated or taken from
another system.

## Setup and limits

* One machine: Apple M5, 10 cores, 16 GB, macOS, Go 1.27.4.
* Kafka (single KRaft broker, replication factor 1), Redis, PostgreSQL, the
  simulator, the processor, the API and the load generator **all share that
  machine**. There is no network between them. Numbers will differ on separate
  hosts, with replicated Kafka, or with fsync-bound storage.
* Infrastructure ran natively (`scripts/native-infra.sh`), not in containers,
  for these runs. The Docker Compose stack was run separately (see
  `docs/running.md`) but is not what these numbers measure.
* Each configuration was run **once**. There are no confidence intervals;
  differences of a few tens of percent between single runs should not be
  over-read.
* "Latency" for the pipeline is the time from the producer's timestamp on a
  sample to that sample's state being visible in Redis. Both ends are on one host and one clock.

## 1. Sustained ingest, 10,000 vehicles

10,000 simulated vehicles each reporting every 200 ms (a 50,000 events/s target),
JSON codec, one processor instance, 40 s.

| Metric | Result |
|---|---|
| Emitted / acked / processed | 1,985,001 / 1,985,001 / 1,985,001 |
| Producer rate | 49.7k events/s sustained (the simulator's own pace) |
| Events lost, DLQ, sequence gaps | 0, 0, 0 |
| End-to-end latency p50 / p95 / p99 / max | 4.8 / 7.3 / 9.4 / 31.4 ms |
| Processor memory (RSS) | about 174 MB |
| Processor CPU (`ps`, lifetime average) | about 33% of one core |
| Simulator memory / CPU | about 231 MB / 37% of one core |

The platform held the target rate with margin: the producer, not the
processor, set the pace (see section 3). Latency covers all 1,985,001 samples (`bench/results/throughput-latency.json`). "Events lost" is
established by reconciling the simulator's emitted count with the per-vehicle
highest sequence number in Redis (`bench verify`).

## 2. Recovery: kill -9 the processor under load

Same load, with the processor killed with `SIGKILL` 15 s in, left down for 5 s, then restarted
(`scripts/bench-recovery.sh`).

| Metric | Result |
|---|---|
| Peak backlog while down and restarting | 463,789 events |
| Restart until backlog under 25k events (about 0.5 s of production) | 7.4 s |
| Events emitted / highest sequence applied / lost | 2,233,254 / 2,233,254 / 0 |
| Sequence gaps observed | 0 |
| Duplicates suppressed after restart | 0 |

No data was lost. The duplicate counter stayed at zero, so this run did not
exercise the redelivery path (the killed process had no uncommitted batch that
overlapped); dedupe is covered by unit and integration tests, not by this
number. The catch-up time is bounded below by the 1 s polling interval of the
measurement.

## 3. Processor capacity: naive vs batched, scaling, codec

A fixed backlog of about 1.49M events is loaded into Kafka with no consumer
running, then N processors start in one consumer group and the time until every
record is processed is measured (`scripts/bench-scaling.sh`). This measures what
the processor can do, free of the simulator's pace.

| Mode | Instances | Codec | Drain time | Events/s |
|---|---|---|---|---|
| naive | 1 | json | 235.2 s | 6,325 |
| batched | 1 | json | 5.7 s | 259,308 |
| batched | 2 | json | 3.7 s | 397,612 |
| batched | 4 | json | 3.9 s | 380,827 |
| batched | 1 | bin | 3.2 s | 472,192 |

How to read it:

* **Naive vs batched** is the clear result: one-record-at-a-time processing with
  per-record commits cannot reach the 50k events/s target; batched processing is
  about 41x faster here.
* The batched drains take only 3 to 6 s, so fixed costs (group join, state
  hydration, 0.5 s polling) are a large share of each time. The rates are lower
  bounds on steady-state capacity.
* **Scaling.** Going from 1 to 2 instances helped. Four instances were no faster than
  two. All instances share one machine with the broker, Redis and Postgres, so
  this run cannot show scaling beyond two instances, and it does not show that
  more instances would not help on separate hardware.
* The binary codec drained faster than JSON on one instance, but each row was
  one run. The codec micro-benchmarks below are the more reliable comparison.

## 4. Dispatch under concurrency

64 concurrent clients post ride requests for 20 s against a live 10,000-vehicle
fleet, once per matcher (`scripts/bench-dispatch.sh`). After each run PostgreSQL
is queried for vehicles with more than one active trip.

| | naive | grid |
|---|---|---|
| Requests | 137,212 | 187,270 |
| Requests/s | 6,861 | 9,364 |
| Assigned (201) | 11,266 | 19,833 |
| No vehicle available (409) | 125,946 | 167,437 |
| Errors | 0 | 0 |
| p50 / p95 / p99 | 5.7 / 23.5 / 31.8 ms | 2.6 / 11.6 / 20.5 ms |
| **Vehicles with more than one active trip** | **0** | **0** |

Most requests end in 409 after the fleet is exhausted, so these figures mix
successful assignments and rejected searches; the number of assigned trips can
exceed 10,000 because vehicles finish trips and become free during the run. The
load generator, API, processor and simulator share the machine. The zero in the
last row is the safety result; the latency rows are a comparison between two
matchers on this machine.

Matcher micro-benchmark (`go test -bench Match ./internal/dispatch`, median of 3):

| Vehicles | naive | grid |
|---|---|---|
| 1,000 | 53.3 µs | 1.3 µs |
| 10,000 | 454 µs | 7.3 µs |
| 50,000 | 2.26 ms | 30.0 µs |

## 5. Codec micro-benchmarks

`go test -bench . ./internal/events`, one telemetry sample, median of 3:

| | JSON | binary |
|---|---|---|
| Encode | 1,090 ns, 6 allocs | 10.2 ns, 0 allocs |
| Decode | 1,729 ns, 5 allocs | 56 ns, 6 allocs |

## Reproducing

Prerequisites: Go, plus Kafka, Redis and PostgreSQL with pgvector (the
scripts expect the native layout from `scripts/native-infra.sh`; set
`KAFKA_BROKERS`, `REDIS_ADDR` and `POSTGRES_URL` to use other instances).

```sh
scripts/native-infra.sh start
go test -run xxx -bench . -benchmem -count 3 ./internal/dispatch ./internal/events
scripts/bench-scaling.sh        # section 3 (about 8 minutes: the naive row is slow)
scripts/bench-recovery.sh       # section 2
scripts/bench-dispatch.sh       # section 4
```

Section 1 has no script of its own; it is these two commands, then a `bench verify`:

```sh
./bin/processor -id p1 &
./bin/simulator -vehicles 10000 -report-every 200ms -seq-base 1000000 -duration 40s
./bin/bench verify -seq-base 1000000 -emitted <emitted from the simulator's last log line>
curl localhost:9100/debug/latency
```
