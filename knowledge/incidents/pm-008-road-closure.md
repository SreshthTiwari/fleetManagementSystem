# Postmortem: simultaneous unexpected_stop incidents from a road closure

Kinds: unexpected_stop

## Summary
Five vehicles raised `unexpected_stop` within 12 minutes, all within 400 m of Valencia and 24th Street. Batteries and motors were normal, and no other incident kinds were present.

## Root cause
Unannounced street closure for a film shoot. The path planner deadlocked waiting for the lane to clear.

## Resolution
Routing team added a temporary exclusion zone. Vehicles resumed after rerouting; `resume` was proposed for two vehicles without passengers.

## Lessons
Clustered unexpected_stop incidents in one place with healthy vehicles are a road obstruction. Escalate to routing, do not treat each vehicle separately.
