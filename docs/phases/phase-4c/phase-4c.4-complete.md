# Phase 4c.4 — Offline recompute in `bundle analyze` (Complete)

**Completed:** 2026-12-22
**Range:** kgwctl 0ccf587..56414ce on `duncandoyle/bundleAnalyze` (PR #26)

## Summary
- `bundle analyze` runs Snellius `v0.10.0` offline on the bundle and compares its findings with those recorded at capture (D-043, Tasks 21–25).
- Recomputed findings, differences and offline gaps appear in the text and JSON output and join the exit rule.
- The test bundles no longer carry the host's network address: envtest advertises `192.0.2.1`, and a guard test scans every test archive (AGENTS §26).
- The recorded-report memory guard is 448 MiB (D-044).

Evidence: Codex round 6 releasable at 94b15d5. Local `-race` suite on Go 1.26.0 (CI's version) passed after the Snellius version test fix. The tests at the phase head are in phase-4c-complete.md.

## Sub-phases (phase record only)
n/a

## Reviews
Design: [4c.4-design-codex.md](reviews/4c.4-design-codex.md) to r8, with triage. Implementation: [4c.4-codex.md](reviews/4c.4-codex.md) to r6; r3 to r6 releasable, with triage.

## Waivers
none

## Deliverables
- `internal/bundleview` offline recompute on the stock Snellius registry; `internal/print` recompute sections.
- Writer-produced and older-writer recompute fixtures; `bundle analyze` heap budget test; a live-check case.
- `internal/testenv`: the fixed advertise address and the host-details guard. kgwbundle draft PR #2 cleans its fixtures the same way.
- Docs: D-043, D-044, README and `docs/output.md`.

## Notes for later phases
- The unpushed history was rewritten on 2026-12-17 to remove the host address; the review files map old to new commit IDs.

## Deferred / open
- Cut the memory of kgwbundle's `DecodeCheck` (D-044; branch `duncandoyle/checkOnce` in kgwbundle).
- Codex r4 P4: collisions in the host-details guard.
- Codex r5 P3: check the exact EndpointSlice address in the stored fixtures.
- Codex r6 P3: check the exit code in the built-binary Snellius version test.
- kgwbundle PR #2 (fixtures without the host address): merge and release need owner approval.
- kgwctl#25 (Snellius v0.10.0 notice) closes with the v0.3.0 release.
