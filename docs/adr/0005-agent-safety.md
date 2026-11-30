# ADR 0005: Read-only assistant, human-approved actions, untrusted tool output

**Status:** accepted

## Context
An LLM with access to fleet tools can be steered by text in the data it reads
(incident summaries, knowledge documents), and wrong actions here move vehicles.

## Decision
* The assistant's token has the `agent` role: it can read and call
  `propose_action`, never approve. A proposal creates a `pending_actions` row and
  an operator approves it in the dashboard; a requester cannot approve its own
  proposal. Proposals are validated (allowed actions, vehicle state, a reason that
  cites evidence, per-vehicle limits).
* Tool arguments are validated against JSON schemas before any backend call.
* Tool output is wrapped in a randomly generated boundary and labelled as
  untrusted data; a sanitizer flags known injection phrasing before it reaches the
  model.
* The final answer is a forced `submit_report` call. Each finding must cite
  evidence ids that tool results actually contained; otherwise the agent is told
  what failed and retries.

## Consequences
* The strongest control is structural: even a fully hijacked model cannot change
  vehicle state without an operator approving.
* The sanitizer is a pattern list. On the offline set, it flagged 20/20 plain
  injection samples and 0/24 benign samples, and **missed all 4 paraphrased or
  non-English attacks** (`eval/results/injection.json`). It reduces noise but is
  not a boundary.
* The grounding check catches fabricated evidence ids, not subtle misreadings
  of real evidence.
