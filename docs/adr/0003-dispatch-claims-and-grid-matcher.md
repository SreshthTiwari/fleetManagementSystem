# ADR 0003: Three-layer vehicle claims and a grid matcher

**Status:** accepted

## Context
Two riders must never be assigned the same vehicle, including across several
API instances, and a request must not scan 10k vehicles under a global lock.

## Decision
**Safety** comes from three independent layers, each catching what the one
before cannot:
1. in-process: a lock-free compare-and-swap on the vehicle's claim flag;
2. cross-instance: Redis `SET NX` with a 90 s TTL, released with a
   compare-and-delete script so a late release cannot free someone else's claim;
3. durable: PostgreSQL partial unique index `one_active_trip_per_vehicle`.

Losing a claim excludes that vehicle for the request and re-runs the match.

**Speed** comes from a spatial grid (500 m cells). The search expands ring by
ring and stops when the next ring cannot beat the best candidate, using the fact
that cost is at least the ETA, which grows with distance. A naive matcher (one
mutex, linear scan) sits behind the same interface as the baseline.

## Consequences
* A matcher micro-benchmark shows 2.26 ms (naive) against 30 µs (grid) per match at
  50k vehicles. Under 64 concurrent HTTP clients with a live 10k fleet, the grid
  matcher sustained 9.4k requests/s against 6.9k, p99 20 ms against 32 ms.
* Both matchers ended with zero vehicles holding more than one active trip.
* The Redis layer is a lease, not a lock: if it expires while a trip is
  still assigned, the Postgres index still prevents a second active trip.
* Idempotency-Key on ride requests makes client retries safe.
