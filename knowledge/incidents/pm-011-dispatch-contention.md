# Postmortem: burst of 409 no-vehicle responses at a stadium event

Kinds: dispatch

## Summary
During a stadium event, 38% of ride requests in ten minutes returned 409 while 140 vehicles were idle elsewhere in the city.

## Root cause
Demand was concentrated within 3 km of the stadium where only 12 eligible vehicles existed. Vehicles beyond 8 km were out of range by design, and many nearby vehicles were below the 25% battery floor.

## Resolution
No platform fault. Supply was repositioned manually and the maximum search radius was kept unchanged.

## Lessons
409 responses with plenty of idle vehicles elsewhere indicate local supply shortage, not a bug. Check battery levels and radius before suspecting the dispatcher.
