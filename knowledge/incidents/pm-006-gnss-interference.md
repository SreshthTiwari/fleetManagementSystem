# Postmortem: GPS anomalies clustered near the port (GNSS interference)

Kinds: gps_anomaly

## Summary
Eleven vehicles raised `gps_anomaly` within six minutes near Pier 80. Each jumped 40 to 60 km and returned on the next sample.

## Root cause
Temporary GNSS interference from a nearby vessel. Positions returned to normal when the vessel moved.

## Resolution
Platform behaviour was correct: stored positions were not updated, so dispatch kept using last good locations. Safety team notified.

## Lessons
Many gps_anomaly incidents in one area at once point to external interference, not vehicle faults. Single anomalies are low priority.
