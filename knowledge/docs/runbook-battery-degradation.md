# Runbook: Battery degradation and abnormal drain

Applies to incident kind `battery_degradation`, `battery_critical` and the `battery_health` table.

## What the detector measures
The processor compares measured battery loss against the physical model over a window of 1.5 km of driving (or 30 samples when parked): expected loss is 0.30 percentage points per km plus 0.0008 points per second of idle time. A window is flagged when measured loss exceeds 2.5 times the expected loss plus a 0.4 point slack. The measured rate is stored as `drain_pct_per_km` and smoothed with an exponentially weighted average.

## Interpreting results
- Drain 2x to 3x the model, sustained across several windows, indicates cell imbalance or a failing module. Schedule the vehicle for inspection.
- Drain that is 6x or more the model, sudden onset, and also present while parked, indicates a hardware fault such as a shorted cell, a stuck contactor or a parasitic load. Remove the vehicle from service immediately.
- Drain elevated only while driving, normal while parked, points at the drivetrain (dragging brake, tyre pressure, motor inefficiency) rather than the battery. Check `motor_overheat` incidents on the same vehicle.
- Cold weather raises drain moderately (up to about 1.3x). A fleet-wide shift in drain with no single outlier is environmental, not a vehicle fault.

## Actions
1. Propose `force_charge` for an idle vehicle below 40% showing abnormal drain, then re-measure after the charge.
2. Propose `return_to_depot` for a vehicle with repeated degradation incidents, or any vehicle flagged with `battery_critical` that is idle.
3. Never dispatch a vehicle below 25% battery. The dispatcher already enforces this together with a 12% reserve after the trip.
