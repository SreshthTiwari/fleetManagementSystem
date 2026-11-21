# Postmortem: sudden severe battery drain, including while parked (veh-002201)

Kinds: battery_degradation, battery_critical

## Summary
veh-002201 lost 31% battery in 40 minutes while idle in a parking bay. Measured parked drain was about 8 times the idle model. `battery_degradation` was raised within 30 samples, then `battery_critical` at 9%.

## Root cause
A shorted cell created a parasitic discharge path. Drain appeared in both driving and parked windows with abrupt onset.

## Resolution
Vehicle removed from service via `return_to_depot` and battery pack replaced.

## Lessons
Severe drain that is also present while parked, with sudden onset, is a hardware fault: remove the vehicle immediately rather than charging it.
