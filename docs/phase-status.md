# Phase status

## Phase
Phase: 4c — Bundle analysis (D-037)
Base: 7e0ef6f99a783a426e66adcbcf2a044d8f90affc
Author: claude (Opus 5.5)
Advisory: none
Docs: docs/phases/phase-4c/
Status: design and plan r5 approved by the owner 2026-11-30 ("approve and go"); O1–O5 decided. 4c.1 and 4c.2 closed 2026-12-01, 4c.3 closed 2026-12-02 (kgwctl `v0.2.0`). 4c.4 and 4c.5 closed 2026-12-22. Next: the phase Codex review, then the kgwctl `v0.3.0` release gate, which waits on the xdsview `v0.10.0` tag (D-046).

### Queue
- [x] 4c.1 format module and reader (Tasks 1–4) — phase-4c.1-complete.md; kgwbundle `v0.1.0`
- [x] 4c.2 bundle additions (Tasks 5–7, 9) — phase-4c.2-complete.md; kgwbundle `v0.2.0`
- [x] 4c.3 `bundle analyze` (Tasks 10–13) — phase-4c.3-complete.md; kgwctl `v0.2.0`, kgwbundle `v0.2.1`
- [x] 4c.4 offline recompute (Tasks 21–25, D-043) — phase-4c.4-complete.md
- [x] 4c.5 bundle writer fields (Tasks 14–20, 19a, D-042) — phase-4c.5-complete.md; kgwbundle `v0.3.0`
- [x] Phase-level: bundle command tests in their own package (D-045, fd55fe5); xdsview lost-listener field (D-046, 6f4dcd0, on the xdsview `main` commit until the `v0.10.0` tag)
- [ ] Phase Codex review of 7e0ef6f..HEAD, with triage ← CURRENT
- [ ] go.mod on the xdsview `v0.10.0` tag; release gate for kgwctl `v0.3.0` (PR #26)

### Exit gates
- [ ] tests/vet pass (observed)
- [ ] all queue items done or deferred
- [x] design+plan cross-model review + triage (five Codex rounds, reviews/design-codex*.md)
- [ ] phase cross-model review + triage
- [ ] decisions.md / design / plan in sync with code
- [ ] phase-4c-complete.md written, roadmap updated, tracked items closed

## Sub-phase
none (4c.5 closed 2026-12-22)

## Program
- Program file: https://github.com/DuncanDoyle/kgateway-tooling/blob/main/program.md (local: `../kgateway-tooling-claude/program.md`)
- Consumed in Phase 4b: E15 (xdsview `v0.7.1`, kgwctl#15 and #17) and the Snellius part of E7 (`v0.9.0`, kgwctl#16).
- xdsview D-023 (owner approved 2026-11-26): downstream builds replace the kgateway module with a wrapping module under their own name. The module set passed to `provenance.Compose` is a seam a downstream build changes through `pkg/cli`. Never select claims by `Claim.Module` or `kgateway.ModuleName`; use `Resolve` and the assertions.
- Phase 4c start (2026-11-29): program read at kgateway-tooling 6bc00f9 (Component roles: kgwctl owns the bundle format, capture and redaction; Snellius owns the engine and bundle mode). Open cross-repo issues: kgwctl #19 (xdsview v0.7.3, optional bump, taken in 4c), #13 (E14), #8 (E2), #2 (E5); snellius #74 (E16, with the owner's alert-to-bundle inputs of 2026-11-29). xdsview: none.
- Waiting on: E16 (proposed, snellius#74): where the bundle-to-snapshot reader lives is agreed with Snellius in the 4c design. Phase 5 follows 4c. Phase 6 needs E7 and E15, and both are delivered.
- Consumers: Snellius bundle mode (E16, proposed).

## Carry-over (deferred to later phases)
- Phase 4 deferred list: docs/phases/phase-4/phase-4-complete.md "Deferred / open".
- Phase 4b deferred list: docs/phases/phase-4b/phase-4b-complete.md "Deferred / open".
- kgwctl#8: Snellius list-only and namespace-scoped reads; the owner schedules it.
- kgwctl#13 (E14): live xDS convergence diagnostic; slot to be decided.
- `get`/`describe` for list-only kinds (Phase 2.1 ruling).
- `--only`, `--exclude`, `--fail-on`, repeatable `-n`, controller logs (D-015).
- A narrow `pkg/cli` facade for vendor cluster commands (D-015).
- A generated per-command reference (owner said yes 2026-11-21).

## Notes
- GitHub repo: https://github.com/DuncanDoyle/kgwctl (`kgwctl` remains a working name, D-006).
- 2026-11-06 Phase 1 closed: docs/phases/phase-1/phase-1-complete.md.
- 2026-11-20 Phase 2 closed: docs/phases/phase-2/phase-2-complete.md.
- 2026-11-21 Phase 3 closed: docs/phases/phase-3/phase-3-complete.md.
- 2026-11-27 Phase 4 closed: docs/phases/phase-4/phase-4-complete.md.
- 2026-11-28 Phase 4b closed: docs/phases/phase-4b/phase-4b-complete.md. Gates at d5ffd66: `make test` (race, envtest) exit 0 on 18 packages; `make lint`, `go mod tidy -diff` and `goldens-check` clean; `routes` live check passed. Released as `v0.1.0`.
- 2026-11-28 `v0.1.1`: xdsview v0.7.2 keeps an explicit index certainty on a tie, so kgwctl dropped its own normalisation (D-036, kgwctl#18). Review: docs/phases/phase-4b/reviews/v0.1.1-codex.md (release; P2 and P3 fixed, P4 deferred to xdsview).
- 2026-12-22 4c.4 and 4c.5 closed: phase-4c.4-complete.md, phase-4c.5-complete.md. Program (kgateway-tooling session): kgwctl `v0.3.0` needs xdsview `v0.10.0` (E16).
- 2026-12-02 Release kgwctl `v0.2.0`: tag at 117d76f (`main` fast-forwarded), review files `reviews/release-v0.2.0-codex*.md` over `v0.1.1..117d76f`, owner approved the exact SHA 2026-12-02; CI green on the pull request and on the push to `main`. kgwbundle `v0.2.1` at 779c8dc (tagged before the release gate existed; pre-release check run afterwards: consumer path ok).
- 2026-12-02 4c.3 closed: docs/phases/phase-4c/phase-4c.3-complete.md. Program file kgateway-tooling cf88d11.
- 2026-12-01 4c.2 closed: docs/phases/phase-4c/phase-4c.2-complete.md. kgwbundle `v0.2.0` tagged on green CI; kgwctl requires it; program file kgateway-tooling 4855296.
- 2026-12-01 4c.1 closed: docs/phases/phase-4c/phase-4c.1-complete.md. kgwbundle `v0.1.0` tagged on green CI; kgwctl requires it; program file kgateway-tooling 3b6c87d; kgwctl#19 closed.
- 2026-11-28 D-037: Phase 4c (bundle analysis) comes before Phase 5. Program edge E16 proposed (kgateway-tooling 3b12a79), snellius#74 filed.
- Live cluster: kind `kgwctl-live` (kgateway v2.5.1), admin kubeconfig `hack/live/out/admin.kubeconfig`, context `kind-kgwctl-live`. Stop the other kind clusters on colima before a live check.
