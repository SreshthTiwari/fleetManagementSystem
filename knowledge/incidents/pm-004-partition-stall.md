# Postmortem: mass comm_failure from a stalled Kafka partition consumer

Kinds: comm_failure

## Summary
At 14:02, 840 vehicles raised `comm_failure` within the same second. Fleet vehicles were healthy. Consumer lag for partitions 3 and 7 had grown for two minutes before the incident burst.

## Root cause
The processor holding partitions 3 and 7 was blocked on slow PostgreSQL writes. Its silence sweeper ran while no records were being processed, so every vehicle on those partitions looked silent.

## Resolution
Sweeper now suspends itself while the consumer is stalled and applies a grace period on resume. All 840 incidents auto-resolved. Backpressure was verified: no records were dropped.

## Lessons
A comm_failure burst that follows rising consumer lag is a platform fault. Check lag and the postgres flush latency before dispatching recovery.
