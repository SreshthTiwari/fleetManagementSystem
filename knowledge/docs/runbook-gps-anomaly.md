# Runbook: GPS anomalies and corrupt positions

Applies to incident kind `gps_anomaly`. Raised when consecutive samples imply a speed above 70 m/s (252 km/h), which is physically impossible for this fleet.

## Platform behaviour
The sample is not discarded. All other fields (battery, diagnostics) are still applied, but the stored position is not updated, so the vehicle stays at its last good location on the map and in the dispatch index. The incident resolves on the next sane sample. A single glitch is normal and low priority.

## Triage
- One isolated anomaly: urban canyon or multipath. No action.
- Repeated anomalies on one vehicle, three or more per hour: failing GPS receiver or antenna. Schedule service.
- Anomalies on many vehicles in the same area simultaneously: GNSS interference or jamming. Escalate to the safety team, because the vehicles may also be mislocalised without tripping the speed check.

## Cautions
A jump that implies slow speed (for example a drift of tens of metres) is not detected by this rule. Do not treat the absence of a `gps_anomaly` incident as proof of good localisation.
