# Postmortem: unexpected_stop caused by degraded lidar speed limit (veh-005310)

Kinds: unexpected_stop, diagnostic_critical

## Summary
veh-005310 stopped on a trip with passenger on board. A LIDAR_DEGRADED warning had been emitted earlier. The vehicle reduced speed progressively and then halted when range fell below the safe stopping distance.

## Root cause
Lidar window contamination from road spray.

## Resolution
Remote assistance completed the trip manually at low speed, lens cleaned at depot.

## Lessons
A progressive speed decrease before a stop, preceded by LIDAR_DEGRADED, is a perception limit rather than a deadlock.
