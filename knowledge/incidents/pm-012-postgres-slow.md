# Postmortem: processor backpressure during a PostgreSQL maintenance window

Kinds: pipeline

## Summary
Consumer lag climbed to 2.1 million records over eight minutes while end-to-end p99 reached 41 seconds. No data was lost.

## Root cause
A manual VACUUM FULL on the telemetry_samples table held a lock. The processor retried the Postgres sink with exponential backoff and refused to commit offsets, so lag accumulated in Kafka instead of memory.

## Resolution
After the lock released, the backlog drained in under four minutes. Duplicates caused by redelivery were suppressed by sequence number. Maintenance procedure changed to avoid full-table locks.

## Lessons
Rising lag with retries on the postgres sink is a database problem. Backpressure is working as designed; scaling out processors will not help.
