# Postmortem: isolated comm_failure when entering a tunnel (veh-003120)

Kinds: comm_failure

## Summary
veh-003120 raised `comm_failure` for 40 seconds while driving through the Sunset tunnel and resolved itself. Status at last report was en_route.

## Root cause
Known cellular dead zone. No other vehicles affected, battery and diagnostics normal.

## Resolution
No action. Added the tunnel to the geo-fence list of expected dead zones for triage.

## Lessons
A single vehicle with a short silence in a known coverage gap is not a fault. Check location in the incident evidence before escalating.
