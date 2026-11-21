# Postmortem: fleet-wide elevated battery drain during a cold snap

Kinds: battery_degradation

## Summary
Forty vehicles raised `battery_degradation` in two hours. Measured drain was 1.4 to 1.6 times the model on every vehicle, with no outliers.

## Root cause
Ambient temperature fell to 2 degrees C. The model has no temperature term.

## Resolution
No vehicle faults found. Thresholds were left unchanged, and an on-call note added to check fleet-wide uniformity before inspecting vehicles.

## Lessons
When many vehicles drift together by a similar ratio, it is environmental. A real hardware fault shows up as an outlier.
