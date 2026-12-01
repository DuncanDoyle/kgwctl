# Phase 4c.2 — Bundle additions (Complete)

**Completed:** 2026-12-01
**Range:** kgwctl ff8a244..d313cd5 on `duncandoyle/bundleAnalyze`; kgwbundle 7c9089b..f4426d0, tagged [`v0.2.0`](https://github.com/DuncanDoyle/kgwbundle/releases/tag/v0.2.0)

## Summary
- The bundle records Namespace name and labels, EndpointSlices and backend Services within the `-n` bound (Task 5). Backend namespaces outside `-n` are listed in `scope.outsideBound`: a scope exclusion, shown and not a gap (R18, design §3.3).
- A new skippable `api` collector writes `cluster/served.json` (every served kind, plus discovery failures) and `cluster/crds.json` (Gateway API CRD names, served versions, bundle-version and channel annotations, and the names of any annotation clipped at 256 bytes). A partial discovery failure records a failed `cluster` item, so the collector is `partial` (Task 6).
- Config-dump redaction keeps the JSON type of every field the listener decode reads, including inside `error_state.failed_configuration`; a writer test over the recorded dumps pins it (Task 6).
- `check/check.json` in a bundle carries `producer: {kgwctl, snellius}` from build data; an unknown or locally replaced version reads `unknown`. `check -o json` is unchanged (Task 7).
- kgwbundle `v0.2.0` exposes the new wire types and typed decoders (`DecodeServed`, `DecodeCRDs`, `DecodeCheckProducer`); a malformed payload returns `ReasonInvalidPayload`, which consumers treat as a gap. Format version stays 1 (additive). kgwctl requires `v0.2.0` (Task 9).

Evidence at kgwctl d313cd5: `make lint` ok; `make test` (race, envtest) ok on 18 packages. kgwbundle CI green on f4426d0 (vet, gofmt, race tests, memory guards).

## Sub-phases (phase record only)
n/a

## Reviews
Per-task Claude reviews: Tasks 5, 7 and 9 approved with minor points; Task 6 approved, its three minor points fixed in one round. Cross-model (Codex) review of the whole sub-phase before the tag:

| Review | Result |
|---|---|
| [4c.2-codex.md](reviews/4c.2-codex.md) | 3 P1, 2 P2, 1 P3, all accepted (R18 for outside-bound scope) |
| [4c.2-codex-r2.md](reviews/4c.2-codex-r2.md) | 5 of 6 addressed; decoder shapes, empty producer version (P1), two minor; all accepted |
| [4c.2-codex-r3.md](reviews/4c.2-codex-r3.md) | all addressed; would tag `v0.2.0`; one P3 test isolation fixed |

## Waivers
none

## Deliverables
- kgwctl: workloads collector additions, `api` collector and its JSON writers, check producer, test-proxy `Match.Path`, writer fixtures `partial-discovery` and `outside-bound`, docs/output.md "Bundle API files" and producer rows.
- kgwbundle `v0.2.0`: `cluster.go` wire types and decoders, `Scope.OutsideBound` and `OutsideBoundOmitted`, reader fixtures `refused-members` and `outside-bound-cut`, `bounded-manifest` writer fixture.
- Program file: E16 records kgwbundle `v0.2.0` (kgateway-tooling 4855296).

## Notes for later phases
- Rulings R13–R18 are in the SDD ledger. R13: `--no-endpoints` keeps EndpointSlices and Services. R15: served kinds cover every API group (names only). R16: `api` collector. R17: `bounded-manifest` stands in for a minimal manifest. R18: outside-bound namespaces only in scope.
- 4c.3 must treat `ReasonInvalidPayload` as a gap, and read `scope.outsideBound` as shown, not a gap.
- The `partial-discovery` fixture relies on client-go reporting a stale group version in envtest's `/apis` response as a failed group version.
- xdsview `v0.9.0` (kgwctl#21) includes `v0.8.0`'s listener-only parse (kgwctl#20); 4c.3 takes it. Goldens with link evidence change their version string (v2.5.1 → v2.5.2).

## Deferred / open
- A shared `memberLimit.refused > 0` writer archive (~200 000 members); the writer boundary test covers the real limit, and the reader fixture `refused-members` covers the metadata.
- Minor (Task 5): an `Operation` label says List on a Get; repeated denial errors under `-n`.
- Minor (Task 7): unchecked type assertions in `bundle_check_test.go`.
- Minor (Task 9): an over-long `Bound` doc comment; a double status conversion in `discoveryFailures`.
