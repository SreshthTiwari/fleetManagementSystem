# Runbook: Dispatch failures and no-vehicle responses

## Symptom
Ride requests return HTTP 409 "no vehicle available", or the share of trips with status `failed` rises.

## Causes in order of frequency
1. Demand exceeds idle supply in the pickup area. Vehicles within 8 km of the pickup are considered, and each needs at least 25% battery and 12% remaining after the trip.
2. Many vehicles are charging or offline. Check the fleet summary by status.
3. A platform fault left the dispatch index stale: vehicles marked offline because the API consumer stalled. The API resets silence timers after a stall, so a persistent no-vehicle condition with healthy telemetry is not this.
4. Claim contention: Redis claims `claim:veh:<id>` expire after 90 seconds, and unaccepted claims in the in-memory index expire after 45 seconds. A burst of failed requests followed by recovery is contention.

## Double assignment
A vehicle can never hold two active trips: an in-process atomic claim, a Redis claim and a PostgreSQL partial unique index all enforce it. A conflict is resolved by retrying with another vehicle and is counted in `fleet_dispatch_conflicts_total`.
