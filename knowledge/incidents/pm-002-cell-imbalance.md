# Postmortem: gradual battery degradation on veh-001877

Kinds: battery_degradation

## Summary
Vehicle veh-001877 raised repeated `battery_degradation` incidents over two days. Measured drain was 0.78 percentage points per km against the model's 0.30, about 2.6 times expected, and normal while parked.

## Root cause
Cell imbalance in module 4 reduced usable capacity. Parked drain was normal, which ruled out a parasitic load.

## Resolution
`force_charge` followed by balancing at the depot restored 0.33 points per km. The battery_health EWMA took about eight windows to return to normal.

## Lessons
A moderate sustained drain ratio of 2x to 3x that appears only while driving is a capacity problem, not a hardware short. Schedule inspection, do not pull the car at once.
