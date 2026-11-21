# Runbook: Telemetry pipeline lag and consumer failures

## Indicators
Consumer lag (`fleet_consumer_lag_records`) growing, end-to-end p99 latency rising above one second, or the dashboard map updating late.

## Diagnosis
- Lag growing while processor CPU is saturated: scale out by adding processor instances, up to one per telemetry partition (12 by default). Throughput scales roughly linearly until partitions are exhausted.
- Lag growing and the `postgres` flush histogram is slow: the database is the bottleneck. The processor retries and applies backpressure rather than dropping data; offsets are committed only after the batch is persisted.
- Retries rising in `fleet_processor_retries_total` for the `redis` sink: Redis is unavailable. Recovery is automatic once it returns, and duplicates are suppressed by sequence number.
- A rebalance storm (rebalances rising repeatedly): a processor is crash-looping or exceeding its session timeout.

## Poison messages
Records that fail decoding or validation go to the dead-letter topic `fleet.telemetry.dlq` with headers naming the reason and the source topic, partition and offset. The consumer never blocks on a poison record. Fix the cause, then replay with `cmd/replay`.

## Recovery expectations
After a processor crash, uncommitted records are redelivered to another instance. Redelivered records that were already applied are dropped by the sequence check, so state is effectively exactly-once.
