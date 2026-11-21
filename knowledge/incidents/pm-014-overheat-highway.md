# Postmortem: motor overheat from sustained high speed (veh-007712)

Kinds: motor_overheat

## Summary
veh-007712 raised `motor_overheat` after twenty minutes of continuous highway driving at 85 km/h, with no cooling diagnostics.

## Root cause
Driving profile, not a hardware fault. Temperature returned to normal after the vehicle slowed.

## Resolution
No service needed. Route preference adjusted to avoid sustained high-speed segments for this vehicle class.

## Lessons
Overheat with no MOTOR_COOLING_DEGRADED diagnostic and a clear high-speed history is a driving profile issue.
