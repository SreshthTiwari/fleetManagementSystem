# Postmortem: coolant pump failure caused mid-trip stop (veh-000412)

Kinds: motor_overheat, unexpected_stop, diagnostic_critical

## Summary
Vehicle veh-000412 stopped on Mission Street with a passenger on board. Three incidents opened within four minutes: `diagnostic_critical` (MOTOR_OVERTEMP), `motor_overheat` (118 degrees C) and `unexpected_stop` (severity 3).

## Timeline
- T-11 min: warning diagnostic MOTOR_COOLING_DEGRADED, ignored (severity 2).
- T-3 min: motor temperature crossed 105 degrees C, vehicle derated to walking speed.
- T+0: speed fell below 1 km/h, unexpected_stop raised 90 seconds later.

## Root cause
Coolant pump bearing failure. The stop was the safety system holding the vehicle, not a navigation fault.

## Resolution
Remote assistance contacted the passenger, a replacement vehicle was dispatched, and the car was recovered. The `resume` action was deliberately not used, because the vehicle was still overheating.

## Lessons
Treat MOTOR_COOLING_DEGRADED followed by a speed drop as an overheat precursor. A stop together with an active motor_overheat incident is a thermal derate, not a path-planning deadlock.
