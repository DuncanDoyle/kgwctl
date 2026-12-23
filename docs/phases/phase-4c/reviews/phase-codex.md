# Phase 4c review (round 1)

Scope: kgwctl 7e0ef6f..13e39e1. Reviewer: cli codex, resolved_model gpt-6.3-astra, status ok. Author: claude (Opus 5.5). Cross-model: yes. The reviewer calls this a partial review; round 2 follows.

## Findings

**P2 · correctness — The test split breaks the documented conformance fixture regeneration workflow.**

`internal/app/bundlecmd/bundle_conformance_test.go:272`, `internal/app/bundlecmd/bundle_check_test.go:737`, `kgwbundle@v0.3.0/testdata/conformance/README.md:48`

Both fixture writers moved to `bundlecmd`, but kgwbundle’s regeneration instructions still run:

```sh
go test ./internal/app -run 'TestConformanceFixtures|TestBundleCheckRecordsCompare' -count=1
```

Go can succeed with neither test selected. The subsequent regeneration step can therefore produce summaries from stale writer archives. This matters for E16 because those archives establish interoperability between independently released modules.

Update the kgwbundle instructions to target `./internal/app/bundlecmd` and verify that regeneration actually writes the expected archives. The affected instructions are in the dependency repository.

**P2 · correctness — The zero-result coverage rule depends on an implicit nonempty selection.**

`internal/bundleview/offline.go:210–226`, `internal/bundleview/recomputed.go:230–243`, `docs/phases/phase-4c/design.md:497`

The design says zero result installs always constitute a gap. The implementation calculates `max(0, selected-decided)` and emits a selection gap only for a positive shortfall. With zero selected installs and zero result installs, that calculation produces no gap.

I found no corresponding nonempty-selection check in kgwctl’s manifest coverage logic. Other gaps could independently prevent a complete verdict. I did not establish an end-to-end archive that reaches exit 0 through this case, so I would treat this as a specification mismatch pending that verification, rather than a demonstrated false-clean exit.

Resolve the discrepancy explicitly and cover the zero/zero case.

## Changes since the sub-phase reviews

| Change | Assessment |
|---|---|
| `fd55fe5` — test split | The normalized assertion and test-name comparison showed no lost assertions. Shared fixture paths resolve from the module root, local goldens resolve from each test package, and the built-binary test adjusts its working directory correctly. The external regeneration instructions are the exception above. |
| `fd55fe5` — memory guards | `Makefile:16` and `.github/workflows/ci.yaml:33` target both `internal/bundleview` and `internal/app/bundlecmd`, covering `TestRecordedMemory` and `TestBundleAnalyzeMemory`. |
| `fd55fe5` — production hooks | The moved declarations retain their previous implementations. I found no production call-site change or changed command behavior attributable to the move. |
| `6f4dcd0` — listener evidence | D-046 is supported by the pinned parser. `parser.go:164,360–365,400–402` distinguish unreadable lists from individually skipped entries. `parser.go:231–233` also shows why partial coverage alone is insufficient to establish listener loss. The new mixed-loss and synthetic partial-section tests cover the distinction. |
| `13e39e1` — close records | The status and roadmap correctly retain the phase review and tagged xdsview dependency as outstanding release steps. The close records distinguish the completed sub-phases from the pending phase closure. |

## Architecture

The central ownership decisions remain appropriate for E16. kgwbundle owns archive interpretation, Snellius owns offline analysis and comparison, xdsview owns listener parsing, and kgwctl owns presentation and exit policy.

In particular, retaining recorded findings separately from recomputed findings and allowing a recorded warning to determine exit 1 even after offline clearance is consistent with the stated contract. D-046 also removes a dependency on diagnostic wording that would otherwise make parser upgrades fragile.

The selection-count rule deserves particular attention as Snellius evolves. Its correctness depends on the v0.10.0 invariant that an unselected competitor cannot decide an evaluated branch. The design documents that dependency.

## Review limitations

This is a **partial static review**. I inspected the targeted changes, relevant dependency sources, and portions of the wider implementation and prior review records. I did not complete the requested exhaustive per-area diff review and triage reconciliation across all 206 commits. I also did not run tests, as instructed. The supplied author results are encouraging, but GitHub CI remains unverified.

## Verdict

**Phase 4c closure — hold pending completion of the review and resolution of the two P2 items.**

**kgwctl v0.3.0 — conditional hold.** I found no confirmed P1 in the areas inspected. I would require the xdsview v0.10.0 tag bump, successful CI on the resulting release candidate, and completion of the outstanding review before signing off on release.

## Triage
| # | Finding | Dimension | Source | Decision | Note |
|---|---|---|---|---|---|
| 1 | Fixture regeneration steps still name `./internal/app` | correctness | reviewer | accept | Fixed in kgwbundle 5e9f8e5 (PR #2): `./internal/app/bundlecmd`, `-v`, and a check that both tests ran. The command wrote the 40 current archives; `v0.1.1` and `v0.2.x` are kept as they are. |
| 2 | Zero selected and zero result installs add no `selection` gap | correctness | reviewer | accept (design text) | Not reachable as a clean result. A real bundle with no selected install is incomplete in 4c.3: no install skips the install items and `controller-metrics`, and an unknown install leaves a detection input that is not ok. Four real-writer cases on envtest all exit 2, incomplete. Design §15.3 now states the rule for at least one selected install, as §15.6 rule 2 and the code do. |
