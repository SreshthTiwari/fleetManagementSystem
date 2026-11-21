# Runbook: Vehicle communication failure

Applies to incident kind `comm_failure`. The processor raises it when a vehicle that was reporting stops sending telemetry for longer than the silence timeout (default 8 seconds of wall-clock time). It resolves automatically when telemetry resumes.

## Distinguish vehicle faults from platform faults
- One vehicle silent, the rest of the fleet healthy: a vehicle-side fault (modem, power, or tunnel and dead zone). The last known status and battery are in the incident evidence.
- Many vehicles silent at once, especially all vehicles on one Kafka partition: a platform fault. Check consumer lag on the dashboard and processor health first. The processor suspends the silence sweeper while its own consumer is stalled and grants a grace period on resume, so a mass `comm_failure` with zero lag is real.
- A vehicle that goes silent immediately after a `gps_anomaly` or `diagnostic_critical` incident often rebooted its compute stack.

## Actions
1. If the last status was `on_trip`, treat as critical: a passenger is in a vehicle that cannot be reached.
2. Do not dispatch to an offline vehicle. The dispatcher removes silent vehicles from the candidate index automatically.
3. After the vehicle returns, check `missed` samples on the vehicle record. A large gap count after recovery means the vehicle buffered locally and dropped data, and trip distance for that trip may be understated.
