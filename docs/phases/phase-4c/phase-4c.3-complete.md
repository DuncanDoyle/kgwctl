# Phase 4c.3 — `bundle analyze` (Complete)

**Completed:** 2026-12-02
**Range:** kgwctl 8dc046a..117d76f on `duncandoyle/bundleAnalyze` (fast-forwarded to `main`), released as [`v0.2.0`](https://github.com/DuncanDoyle/kgwctl/releases/tag/v0.2.0); kgwbundle f4426d0..779c8dc, tagged [`v0.2.1`](https://github.com/DuncanDoyle/kgwbundle/releases/tag/v0.2.1)

## Summary
- `kgwctl bundle analyze <archive>|-` reads a bundle offline (no kubeconfig, cluster flags refused) and prints the Bundle header, Coverage, Findings recorded at capture, Proxies and Not evaluated, as text or a `BundleAnalysis` envelope.
- Exit codes per §3.3, with the conservative gap rule of D-040: exit `0` only when every record is usable and nothing is found.
- Listener evidence per replica through xdsview `v0.9.0`'s listener-only parse and kgwbundle's `ListenerEvidence`; route joins and convergence read `unknown` with a reason.
- The writer records the proxy inventory outcome on success too (owner decision, D-040; kgwbundle `v0.2.1`).

Evidence at 117d76f: CI green on the pull request and on the push to `main`; `make test` (race, envtest, plus non-race steps) and `make lint` pass; `hack/live-check.sh bundle-analyze` passed on kind (kgateway v2.5.1): admin exit 1 with verdict complete, reader-only exit 1 with verdict incomplete, path and stdin agree.

## Sub-phases (phase record only)
n/a

## Reviews
Per-task Claude reviews for Tasks 10–13 (all approved; minors fixed). Codex reviews of the whole sub-phase: [4c.3-codex.md](reviews/4c.3-codex.md) to r5 (4 P1, 2 P2 and later hostile-input P1s, all fixed). Release gate (AGENTS §23, skill Releases): [release-v0.2.0-codex.md](reviews/release-v0.2.0-codex.md) to r4 over `v0.1.1..candidate`, all fixed except one deferred P3.

## Waivers
none

## Deliverables
- `internal/bundleview` (header, coverage, recorded, proxies), `internal/app/bundle_analyze.go`, `internal/print` text renderer, 85 goldens, README and `docs/output.md`, `hack/live-check.sh bundle-analyze`.
- Writer: `proxyInventory` outcome. CI: non-race steps for the memory guards and the size-budget tests.
- Docs: D-040, design §3.3 and §6.4. kgwbundle `v0.2.1`. Program file: kgateway-tooling cf88d11.
- Separate: proxydump test flakes fixed (kgwctl#23); Snellius race filed (snellius#79); xdsview lost-list field requested (xdsview#35).

## Notes for later phases
- Rulings R18–R22 are in the SDD ledger; R20–R22 are recorded as D-040.
- List-loss detection matches xdsview's warning text until xdsview#35 ships.
- `v0.1.1` was tagged on a red CI run (`TestDescribe` flake, the Snellius race in snellius#79).

## Deferred / open
- A CI step that checks the built binary's check-report producer against `go version -m` (release review r4 P3).
- 4c.4 offline recompute waits on the Snellius library minor (O2).
- Minor items from the per-task reviews are in the review files.
