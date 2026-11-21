# Postmortem: vehicle stuck in charging status with falling battery (veh-006008)

Kinds: battery_critical

## Summary
veh-006008 reported status `charging` for three hours but battery stayed under 8%. `battery_critical` did not fire because the detector ignores charging vehicles.

## Root cause
Charging contactor welded open: the vehicle believed it was charging while receiving no current. The gap in detection was found manually.

## Resolution
Tow to depot. Added a follow-up: charging status with no battery increase over 30 minutes should be flagged (not yet implemented in the detector).

## Lessons
The absence of a battery_critical incident for a charging vehicle is not proof the battery is healthy. Compare battery levels over time.
