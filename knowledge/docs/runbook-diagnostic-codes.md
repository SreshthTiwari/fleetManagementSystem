# Diagnostic code reference

| Code | Severity | Meaning | Typical follow-up |
|------|----------|---------|-------------------|
| CAMERA_LENS_DIRTY | 1 (info) | Camera obstruction detected | Clean at next depot visit. No dispatch impact. |
| MOTOR_COOLING_DEGRADED | 2 (warn) | Coolant flow below spec | Watch motor temperature. Precursor of MOTOR_OVERTEMP. |
| MOTOR_OVERTEMP | 3 (critical) | Motor above 105 degrees C | Vehicle will derate. See motor overheat runbook. |
| BATTERY_DEPLETED | 3 (critical) | Battery reached 0% | Vehicle enters fault status. Requires recovery tow. |
| LIDAR_DEGRADED | 2 (warn) | Reduced lidar range | Vehicle limits speed. Inspect within 24 hours. |
| BRAKE_PAD_WEAR | 1 (info) | Pad wear approaching limit | Schedule maintenance. |

Critical diagnostics raise a `diagnostic_critical` incident at most once per code per 10 minutes of vehicle time per vehicle.
