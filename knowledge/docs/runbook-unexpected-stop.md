# Runbook: Unexpected stop during a trip

Applies to incident kind `unexpected_stop`. Raised when a vehicle in status `en_route` or `on_trip` reports speed below 1 km/h for 90 seconds of vehicle time. Severity is 3 (critical) when a passenger is on board and 2 when driving to pickup.

## Triage
1. Check `get_vehicle` for the last position and status. A vehicle stopped at the pickup or drop-off point within 25 m is arriving, not stuck.
2. Look at open incidents for the same vehicle. A stop together with `motor_overheat` or a critical diagnostic usually means the vehicle's safety system has halted it deliberately (thermal derating or sensor fault).
3. A stop together with `comm_failure` means the vehicle is unreachable: treat as high priority, the passenger cannot be contacted through the vehicle.
4. A stop with no other incident and a healthy battery is typically a path-planning deadlock (blocked lane, construction, double-parked vehicle).

## Actions
- Do not cancel a trip with a passenger on board. `cancel_trip` is only valid before pickup.
- For a stuck vehicle without a passenger, propose `resume` after confirming no fault is active, or `return_to_depot` if the vehicle is idle.
- If three or more vehicles stop within 500 m of each other in ten minutes, suspect a road obstruction and escalate to the routing team rather than treating each vehicle individually.

## Escalation
Critical stop with passenger on board for more than five minutes: page the remote assistance team.
