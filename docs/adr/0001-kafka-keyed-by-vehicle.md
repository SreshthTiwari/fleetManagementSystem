# ADR 0001: Partition telemetry by vehicle id

**Status:** accepted

## Context
Anomaly detection and duplicate suppression are stateful per vehicle and
depend on order: a sequence gap or a falling battery trend only makes sense
within one vehicle's stream.

## Decision
Key every record by vehicle id on a 12-partition topic. Consumers in one group
share partitions; a vehicle's samples are always handled by one consumer, in
order. Processing parallelism is across partitions, not within one.

## Consequences
* Per-vehicle order is guaranteed without locks or cross-instance coordination.
* Parallelism is capped at the partition count (12). Adding consumers beyond that
  does nothing; more partitions must be created before scaling out further.
* A hot vehicle cannot be split across partitions. Telemetry rates are uniform per
  vehicle, so this has not mattered.
* On a rebalance a consumer evicts the revoked partitions' vehicles from memory and
  the new owner re-hydrates them from Redis.
