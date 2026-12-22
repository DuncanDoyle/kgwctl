# Phase 4c.5 — Bundle writer fields (Complete)

**Completed:** 2026-12-22
**Range:** kgwctl d80c9ba..7d40771 on `duncandoyle/bundleAnalyze` (PR #26); kgwbundle up to 61d7b1d, tagged [`v0.3.0`](https://github.com/DuncanDoyle/kgwbundle/releases/tag/v0.3.0)

## Summary
- The bundle writer records the kgwctl#24 fields (D-042): list outcomes and read windows for every read, install detection facts, the labels-marked guarantee and `selectorsClipped`.
- Each recorded check finding carries its compare key and reason (Snellius `v0.10.0`).
- The check report records the build that produced it and the install UID (O14, Task 19a).
- Redaction keeps the value of booleans under credential-named keys (O7) and of known typed Pod fields (O7a).
- `bundle analyze` reads the recorded report through kgwbundle's `DecodeCheck`.

Evidence: Codex round 9 releasable at ee9e21c (kgwctl) and 61d7b1d (kgwbundle). kgwbundle `v0.3.0` tagged on green CI after the owner approved the exact commit. The tests at the phase head are in phase-4c-complete.md.

## Sub-phases (phase record only)
n/a

## Reviews
Design: [4c.5-design-codex.md](reviews/4c.5-design-codex.md) to r13, with triage; the round-13 EndpointSlice finding was rejected by the owner (Snellius D-161). Implementation: [4c.5-codex.md](reviews/4c.5-codex.md) to r9, releasable.

## Waivers
none

## Deliverables
- Writer: list outcomes, read windows, install detection facts, watch selectors, compare keys, producer fields and install UID.
- `internal/redact`: O7 and O7a.
- Regenerated writer fixtures and `bundle analyze` goldens.
- Docs: D-042, design §14 and §15.1, O7a and O14 notes. kgwbundle `v0.3.0`.

## Notes for later phases
- No v0.2.x patch for the redaction fixes (owner, 2026-12-14); they ship in v0.3.0.

## Deferred / open
- Minor items from the per-task reviews are in the review files.
- kgwctl#24 (the writer fields request) closes with the v0.3.0 release.
