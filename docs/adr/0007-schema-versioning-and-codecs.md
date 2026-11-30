# ADR 0007: Versioned envelope, upcasting, and a binary codec

**Status:** accepted

## Context
Producers and consumers deploy independently, so a consumer will see old and new
shapes at the same time, and replays can contain months-old records.

## Decision
Every record is an envelope `{type, v, p}`. Decoders accept every known version and
upcast to the current in-memory type (telemetry v1 reported mph and no motor
temperature; it is converted to km/h with motor temperature unknown). An
unknown version is an error that routes the record to the DLQ rather than a
guess. A `ct` header selects the codec (`json` or a compact `bin` layout).

## Consequences
* Old records stay readable, and `replay dlq` can re-drive records once a decoder
  exists for their version.
* The binary codec encodes in about 10 ns against 1,050 ns for JSON and decodes in
  about 55 ns against 1,730 ns (`bench/results/gobench.txt`). In the drain benchmark one
  binary instance finished a 1.49M-event backlog in 3.2 s against 5.7 s for JSON;
  each configuration ran once.
* The binary layout is positional and starts with a magic byte and a version byte;
  changing its fields means a new version.
