# ADR 0002: At-least-once delivery with idempotent sinks

**Status:** accepted

## Context
The processor writes to three systems (Redis, PostgreSQL, Kafka). Kafka
transactions cover only Kafka, so true exactly-once across all three is not on
offer.

## Decision
Commit offsets only after all three sinks have accepted the batch. Make each
sink safe to repeat:
* Redis: state is overwritten with the latest value; samples with
  `seq <= last_seq` are dropped before they reach any sink.
* PostgreSQL: writes are upserts or `ON CONFLICT DO NOTHING` on deterministic keys.
  Incident ids are a hash of `(vehicle, kind, seq, resolved)`, so a replayed
  detection produces the same row.
* Kafka: the producer is idempotent, and incident ids make a duplicate harmless
  to consumers.

Failed sinks are retried with exponential backoff. Records that cannot be
decoded or validated go to a DLQ instead of blocking the partition. A "naive"
mode (one record at a time, commit per record) is kept as a baseline.

## Consequences
* After a crash between a sink write and the commit, the batch is processed again
  and converges to the same state. In the `kill -9` test, 0 events were lost.
* A sink outage applies backpressure: the consumer stops committing and lag grows
  instead of data being dropped.
* The crash window can re-send incident messages. Consumers must tolerate
  duplicates (the API view and the database both do).
* The naive baseline sustained about 6.3k events/s in this setup against about
  259k for batched (see `docs/benchmarks.md`).
