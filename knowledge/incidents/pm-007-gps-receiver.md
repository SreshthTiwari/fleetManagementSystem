# Postmortem: repeated GPS glitches on a single vehicle (veh-004055)

Kinds: gps_anomaly

## Summary
veh-004055 raised nine `gps_anomaly` incidents in one day while no neighbouring vehicle did.

## Root cause
Loose GNSS antenna connector, found at inspection.

## Resolution
Connector reseated, vehicle returned to service after a test drive.

## Lessons
Repeated glitches on one vehicle only mean a hardware problem. Schedule service after three in an hour.
