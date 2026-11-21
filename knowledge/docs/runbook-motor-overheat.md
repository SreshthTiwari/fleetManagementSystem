# Runbook: Motor overheating

Applies to incident kind `motor_overheat` and diagnostic codes `MOTOR_COOLING_DEGRADED` and `MOTOR_OVERTEMP`.

## Behaviour
Motor temperature normally tracks speed: roughly 45 degrees C idle and up to about 65 degrees C at cruising speed. The detector raises an incident above 105 degrees C and clears it only after the temperature falls below 95 degrees C, so brief oscillations around the threshold do not flap.

## Diagnosis
- `MOTOR_COOLING_DEGRADED` (warning) followed by `MOTOR_OVERTEMP` (critical) within minutes is the classic coolant pump or blockage signature. Expect the vehicle to derate and slow, which then triggers `unexpected_stop` on a trip.
- Overheating with normal coolant diagnostics and sustained high speed is a driving-profile issue, not a hardware fault.
- Overheat together with abnormal battery drain suggests a mechanical drag problem that loads both systems.

## Actions
1. Vehicle idle: propose `return_to_depot`. The vehicle must cool before returning to service.
2. Vehicle on a trip: do not cancel. Let the trip finish at reduced speed, then pull the vehicle at drop-off.
3. Vehicles with two overheat incidents in 24 hours need coolant system inspection before further dispatch.
