# Phase 4c.1 — Format module and reader (Complete)

**Completed:** 2026-12-01
**Range:** kgwctl dd92b6e..6b4b3e3 on `duncandoyle/bundleAnalyze`; kgwbundle (new)..7c9089b, tagged [`v0.1.0`](https://github.com/DuncanDoyle/kgwbundle/releases/tag/v0.1.0)

## Summary
- New module `github.com/DuncanDoyle/kgwbundle` (stdlib + `go.yaml.in/yaml/v3`): wire types and `formatVersion` 1, `memberLimit`, the safe in-memory reader (`Read`), reconciliation, the format-0 legacy mapping, `ItemEvidence`, `DumpEvidence`, `ListenerEvidence`, `UnreliableMessages` and bounded decode helpers. Conformance fixtures (writer-produced and hostile) live in `testdata/conformance`.
- The kgwctl writer emits format 1, refuses more than 199 996 payload members, and applies the module's structural limits before it commits an object or JSON artifact; an object over them is a `structural limit` gap (D-039).
- Payload decode failures are coverage gaps, never archive rejections; config dumps pass a shared depth/node pre-check (D-039, R11).
- Structural budgets (owner, 2026-11-30 and 2026-12-01): YAML 1Mi nodes, JSON 1.5Mi nodes. The memory tests guard the measured peaks at 384Mi (YAML) and 320Mi (JSON); they are regression guards, not bounds (README of the module).
- xdsview `v0.7.3` (kgwctl#19); goldens unchanged.

Evidence at kgwctl 6b4b3e3: `make lint` ok; `make test` (race, envtest) ok on 18 packages. kgwbundle CI green on 7c9089b (vet, gofmt, race tests, memory guards on linux/amd64).

## Sub-phases (phase record only)
n/a

## Reviews
Per-task Claude reviews (Tasks 1–3), each fix round with a scoped re-review. Cross-model (Codex) review of the whole sub-phase before the tag, at the author's choice:

| Review | Result |
|---|---|
| [4c.1-codex.md](reviews/4c.1-codex.md) | 10 findings (8 P1, 2 P2), all accepted; fixed in the final fix wave |
| [4c.1-codex-r2.md](reviews/4c.1-codex-r2.md) | 3 findings not addressed, 4 new (1 P1, 3 P2), YAML memory default rejected; second fix round approved by the owner |
| [4c.1-codex-r3.md](reviews/4c.1-codex-r3.md) | memory basis not established; JSON writer gap (P2); dump test (P3) |
| [4c.1-codex-r4.md](reviews/4c.1-codex-r4.md) | sampler race in the memory test (P2), three P3 |
| [4c.1-codex-r5.md](reviews/4c.1-codex-r5.md) | all addressed; would tag `v0.1.0`; one P3 fixed |

## Waivers
none

## Deliverables
- kgwbundle `v0.1.0` (public repo, CI workflow).
- kgwctl: format-1 writer and member limit, structural admission in `internal/bundle/sink.go`, writer → reader tests, conformance generator (`KGWBUNDLE_CONFORMANCE_DIR`), 64Mi dump memory test, xdsview `v0.7.3`, `go.mod` on kgwbundle `v0.1.0`.
- Docs: D-038, D-039; design R3 and §4.4; plan Task 2; review files above.
- Program file: E16 records kgwbundle `v0.1.0` (kgateway-tooling 3b6c87d).

## Notes for later phases
- Controller rulings R1–R12 are in the SDD ledger; R11 and R12 are recorded as D-039.
- The writer now parses each object once more before it commits it, so peak memory at capture roughly doubles for a large Pod list.
- Pod lists above about 11.7Mi (about 7 000 Pods in one namespace) are a `structural limit` gap.
- The recorded check state is `unknown` per install in the fake-cluster fixtures (no proxy Deployment or stats); decide in 4c.3 Task 12 whether that is a gap.
- xdsview `v0.8.0` (E16 listener-only parse, kgwctl#20) is out; 4c.3 takes it. Tests that list every `model.Snapshot` or `model.Coverage` field need `ListenersOnly` and `Listeners`.

## Deferred / open
- Format-1 fixtures predate Tasks 5–7; regenerate in Task 9 (module `v0.2.0`), with a shared bounded-manifest and `memberLimit.refused > 0` fixture.
- `internal/proxyview/memory_test.go` keeps a two-writer peak sampler (guard 1Gi against 157Mi measured).
- `DefaultDumpLimits` (depth 128, 8Mi nodes) is not measured at its worst case through xdsview; the realistic 64Mi dump peaks at 157Mi.
- Minor: the v0.1.1 fixture generator is not kept (provenance documented); summaries list at most 100 records.
- Minor: commit c236ad4's message omits a test change (nesting 200 → 100 in `TestObjectYAMLStreamBounded`).
