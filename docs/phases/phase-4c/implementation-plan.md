# Phase 4c — Bundle analysis: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

r5, 2026-11-29. Status: approved by the owner 2026-11-30. r2–r5 take the Codex design reviews ([`reviews/design-codex.md`](reviews/design-codex.md), [`-r2`](reviews/design-codex-r2.md), [`-r3`](reviews/design-codex-r3.md), [`-r4`](reviews/design-codex-r4.md)).

**Goal:** `kgwctl bundle analyze <archive>` reads a bundle offline through a shared format module, shows coverage, the recorded check report and per-replica listener evidence; `kgwctl bundle` writes a versioned format with the inputs the checks need; 4c.4 adds the Snellius offline recompute.

**Architecture:** the format module (`kgwbundle`, design §4) holds the wire types, format metadata handling, the reconciling safe reader and the evidence and redaction rules. kgwctl's writer keeps its `pkg/bundle` collector types and converts to the wire types when it writes the manifest (DD-2). `internal/bundleview` *(new)* builds the `BundleAnalysis` view from the reader result. `internal/app/bundle_analyze.go` *(new)* is the command.

**Tech Stack:** Go 1.26, cobra, client-go v0.36.x, Snellius v0.9.0 for 4c.1–4c.3 (the offline-API release, still to come, for 4c.4), xdsview v0.7.3, the new format module (stdlib plus a YAML package).

**Spec:** [`design.md`](design.md) (r5). §n, DD-n and Rn refer to it.

## Global Constraints

- No Kubernetes API request and no kubeconfig in `bundle analyze` (§3.1).
- Gaps in evaluated evidence (§3.3) are never reported as clean; inconsistent, unlisted, truncated and identity-unverified Pod-sourced data are never used as evidence (§4.3, R7).
- Exit codes follow §3.3's precedence; the coverage verdict is in the envelope for every exit code of a readable archive.
- No finding logic in kgwctl: recorded findings are shown as written; recomputed findings come only from the Snellius offline API (§1, §7).
- No decision that depends on a redacted value matching another: route joins read `unknown` (§6.4).
- The clock never advances in offline analysis (§7).
- The archive is untrusted: no extraction to disk; §4.4 limits on a path and on stdin.
- `-n` still bounds every collector; additions stay inside the capture boundary (§5.1).
- `pkg/bundle` stays source-compatible: same types, `ValidatePath`, `ErrInvalidPath` (DD-2, D-009). Manifest bytes change only by added fields.
- Recorded and recomputed findings stay in separate lists (§6.3).
- No vendor or edition names (D-004); say "downstream build". Public repo.
- Goldens are reviewed, not just regenerated.
- Every task ends with `make -C <worktree> test` green; the format module with `go test -race ./...` in its repo.
- Code comments 1–2 lines; Go doc comments on exported identifiers.
- Scratch files only in `.agents-tmp/`; no `cd` in compound commands; every `kubectl`/`helm` call passes `--context`/`--kube-context`.

## Review Focus

1. A `v0.1.1` bundle (format `0`): analyze reads it and lists the missing inputs, without failing or calling it clean.
2. A config dump dropped at its 64Mi cap: the replica is listed as unusable, the run exits 2 when nothing else is found.
3. A bundle captured with only the reader role (logs and port-forward denied): exit 2 with coverage gaps, not 0.
4. A Pod restarted during capture (identity changed, new UID): its evidence is not joined to the new Pod, while resources and the check report are still used.

---

## Sub-phase 4c.1 — Format module and reader (waits on O1)

### Task 1: Module skeleton and wire types
**Files:** new repo `kgwbundle`: `go.mod`, `LICENSE`, `README.md`, `doc.go`, `manifest.go`, `status.go`, `path.go`. kgwctl: `internal/bundle/manifest.go` (conversion), `pkg/bundle/downstream_test.go` (external `_test` package).
**Interfaces:** produces wire types `kgwbundle.Manifest`, `Item`, `Source`, `Replica`, `Container`, `ItemStatus`, `CollectorStatus`, `Scope`, `Install`, `DiscoveryScope`, `Window`, `Exclusion`, path constants, `FormatVersion = 1`. Plain fields: `UID string`, `Phase string`, `Operation string` (DD-2).
- [ ] Test: a manifest written by kgwctl `v0.1.1` (fixture from kind) decodes with `FormatVersion == 0`.
- [ ] kgwctl converts its manifest to the wire types at write time; `pkg/bundle` is unchanged.
- [ ] Byte test: old and new writer output are equal apart from added fields, for populated, zero-value, minimal and placeholder manifests (`Op` text encoding, `omitzero`, key order).
- [ ] `pkg/bundle/downstream_test.go` uses typed `Source`/`Replica` fields, `ValidatePath` and `errors.Is(err, ErrInvalidPath)`, and runs in `make test`.
- [ ] Minimal and placeholder manifests (`manifest.go:299`, `footers.go:38`) carry `formatVersion`.
- [ ] The member limit from this first format-1 writer: more than 199 996 payload members → refused, recorded in `memberLimit` that survives manifest bounding; writer → reader test at the boundary (§4.4).

### Task 2: Reader: metadata, reconciliation, limits
**Files:** `kgwbundle/reader.go`, `metadata.go`, `reconcile.go`, `limits.go`, tests, `testdata/`.
**Interfaces:** `func Read(r io.Reader, opts ReadOptions) (*Bundle, error)`; `ReadOptions{MaxTotal int64}`; `Bundle.Manifest()`, `Bundle.Metadata(name) MetaState` (present, valid, clipped), `Bundle.Records(path) []Record`, `Bundle.Committed(path) (Record, []byte, bool)`, `Bundle.Unlisted() []string`, `Bundle.Collectors()`, `Bundle.Omissions()`, `Bundle.Finalization()`; `Record` carries status, reason, redactions, truncated, `Consistent`, source.
- [ ] Metadata (§4.2): the four root files are recognized; a normal writer archive has zero unlisted members; a missing manifest is an error; a clipped `redactions.json` reports `clipped`.
- [ ] Reconciliation (§4.3): an `ok` and a `dropped` record for one path → both returned, the `ok` one committed; `ok` without member or with a different size → `Consistent == false`; a payload member without a record → `Unlisted`.
- [ ] Limits (§4.4, R3): symlink, hardlink, `..`, second root, case-insensitive duplicate, file/folder clash, member over the 64Mi payload cap or its metadata ceiling, total over cap, more than 200 000 logical entries (PAX headers not counted), gzip bomb, trailing data, a second gzip stream, a manifest at JSON depth 10 000: each returns an error naming the rule (a YAML alias bomb or deep JSON in a payload member is an unusable item through the shared decode helpers, not an archive error, D-039); nothing is written to disk. Same results through a pipe (stdin).
- [ ] Payload cap: writer members at their largest allowed size are accepted at their exact paths (a 64Mi config dump, a 16Mi `stats.txt`, a downstream `Text` artifact at a built-in `metrics.txt` path); metadata ceilings pinned; 199 996 payload members plus metadata accepted, one more refused.
- [ ] A text member ending with the `[kgwctl: truncated: …]` line reports `Truncated`.
- [ ] A newer major format → `ErrFormatTooNew` (R2).

### Task 3: Legacy mapping, evidence and redaction rules, fixtures
**Files:** `kgwbundle/legacy.go`, `evidence.go`, `redaction.go`, `testdata/conformance/*`.
**Interfaces:** `Bundle.Missing() []string` (format 0); `func DumpEvidence(b *Bundle, replica Replica) (Dump, Reason)` per §6.4 with `EndpointsCaptured`; `func UnreliableMessages(b *Bundle, path string) bool` per §5.5.
- [ ] Format `0` lists the inputs format `1` adds (§5.1).
- [ ] `DumpEvidence`: not committed, inconsistent, truncated, UID mismatch, identity not verified → unusable with the reason; `--no-endpoints` → `EndpointsCaptured == false`.
- [ ] Writer-produced fixtures with expected JSON summaries also cover: an active listener with `error_state`; an empty listener section; a missing listener section; a listener section that fails to decode; a `null` static and a `null` dynamic listener entry; two listener sections where the last fails to decode (gap); an earlier section with a malformed entry followed by a valid last section (no gap, exit 0 if otherwise clean); a last section with one malformed entry and one listener with `error_state` (exit 1, gap reported); a failed proxy inventory; a successful empty proxy list; a `--no-endpoints` bundle that is otherwise clean (exit 0).
- [ ] `UnreliableMessages`: `redactions == 0` → false; message pattern hit, `findingsOmitted > 0`, missing entry or unusable footer → true; an unrelated hit → false.
- [ ] Writer-produced fixtures with expected JSON summaries: clean, reader role only, rejected listener, dump with redactions, dump without a route section, `--no-endpoints`, a dropped oversize dump, a truncated `ok` log, identity changed, a cut manifest, `v0.1.1`.

### Task 4: Release and register the module; xdsview v0.7.3
- [ ] Tag `kgwbundle` `v0.1.0`; kgwctl pins the tag (no `replace`).
- [ ] Program file: E16 names the module and version (its own commit in kgateway-tooling, after the owner's O1 decision).
- [ ] Bump xdsview to `v0.7.3`; goldens unchanged; close kgwctl#19 with the commit.
- [ ] File the xdsview cross-repo issue for the listener-only mode (§6.4, DD-4) after the owner's O5 decision; 4c.3 pins that xdsview minor.

## Sub-phase 4c.2 — Bundle additions

### Task 5: Namespaces, EndpointSlices, backend Services
**Files:** `internal/bundle/collect/workloads.go`, `internal/app/bundle_scope.go`, tests.
- [ ] Namespace name and labels for every namespace the run collects from.
- [ ] EndpointSlices and Services in the namespaces the existing workload selection already includes (`bundle_scope.go:206`), within the `-n` bound.
- [ ] Tests: without `-n`, a cross-namespace backend's Services and EndpointSlices are collected; with `-n`, they are not, and the manifest records "outside the run's bound"; redaction tests still pass.

### Task 6: Served kinds, CRD metadata, JSON types
- [ ] `cluster/served.json`: group, version, resource, kind, namespaced, plus discovery failures.
- [ ] `cluster/crds.json`: Gateway API CRD names, served versions, bundle-version and channel annotations.
- [ ] Config dump redaction keeps the JSON type of every field the listener decode reads (names, state objects, `error_state`, addresses): a test over the recorded dumps; credential fields keep D-026 handling.

### Task 7: Check-report producer
- [ ] `check/check.json` adds `producer: {kgwctl, snellius}` (additive; the `Check` golden updates).

### Task 8: Removed
Alert flags dropped (D-038); the number is kept so later task numbers don't change.

### Task 9: Module v0.2.0
- [ ] The module's wire types and reader expose the 4c.2 fields (served kinds, CRDs, producer); tag `v0.2.0`; kgwctl pins it; E16 update in the program file.

## Sub-phase 4c.3 — `bundle analyze`

### Task 10: View and header
**Files:** `internal/bundleview/view.go`, `header.go`, tests.
- [ ] R4: format version, producer, capture start and end, scope.

### Task 11: Coverage and gaps
- [ ] R6, R7: records, collectors (including `partial`), omission counters, `memberLimit` (test on a bounded writer-produced manifest whose dropped-item records were cut), finalization, exclusions, metadata state, unlisted and inconsistent members, `Missing()` for format 0 (Review Focus 1, 3, 4).
- [ ] The conservative gap rule of §3.3: any non-`ok` record anywhere, a cut or placeholder manifest, the check report missing or `incomplete`, an inventoried replica without listener evidence; `notEvaluated` (before 4c.4: the offline checks, logs, stats, metrics).

### Task 12: Recorded report and proxies
- [ ] R8, R9: the saved `Check` as written, with its `incomplete` flag and producer; resources and the check report are used even when a Pod-sourced item fails identity (Review Focus 4).
- [ ] Pin the xdsview listener-only minor (O5).
- [ ] R10, R11 through `DumpEvidence` and `parser.Parse` with `Options.ListenersOnly` (§6.4): the used section must be the last listeners section and decoded; every valid entry in it is evidence, so a listener with `error_state` is a finding even when another entry was skipped; a skipped entry, a fallback to an earlier section or a missing section is a gap; warnings from an earlier replaced section don't count; `routes: unknown` and `convergence: unknown` for every replica; endpoint evidence unknown without endpoints (Review Focus 2).

### Task 13: Command, output, exit codes, release
**Files:** `internal/app/bundle_analyze.go`, `internal/print`, goldens, `docs/output.md`, README.
- [ ] `bundle analyze <archive>|-`, `-o text|json|yaml`, `--max-size`; no kubeconfig loaded (test with an unreadable `KUBECONFIG`).
- [ ] `BundleAnalysis` envelope; text sections per §6.2.
- [ ] Exit codes per §3.3: one test per gap kind with no finding (cut manifest, placeholder manifest, check report missing / `incomplete`, replica with denied dump, missing or undecodable listener section, failed proxy inventory, failed stats with usable dumps, omissions confined to logs, `--skip logs`) → 2; a successful empty proxy list with everything else `ok` → 0; a finding plus a gap → 1 with the gap in JSON; info-only → not 1; a rejected listener → 1; an active listener with `error_state` → 1; R2 and R3 → 2 with empty stdout.
- [ ] Goldens on the conformance fixtures, text, JSON and YAML.
- [ ] `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`.
- [ ] Release `v0.2.0` after CI on the commit is green (O3).

## Sub-phase 4c.4 — Offline recompute (design §15; D-043)

r8, 2026-12-10 (takes the Codex reviews [`reviews/4c.4-design-codex.md`](reviews/4c.4-design-codex.md) to [`-r7`](reviews/4c.4-design-codex-r7.md)). Status: **approved by the owner 2026-12-14 (D-043, O9–O13).** Builds on 4c.5 (branch `duncandoyle/bundleAnalyze`), Snellius `v0.10.0` and kgwbundle `v0.3.0` (local `replace` until its tag, 4c.5 Task 20). The cases for KGWUI-004, 023, 024, the proxy 021, version skew and parity follow Snellius's promotion minors (D-041).

**Prerequisites (4c.5, both met before Task 25):**
- The redaction fix O7a (a reviewed list of typed Pod and Deployment paths keeps its value, design §14.5, D-042 note; other numbers stay masked) gates Task 25 and the release (§15.1). Tasks 21–24 and envtest cases without a projected token do not wait on it.
- The check-report fields of O14 (§15.1): producer `module` and `registry`, and each install's controller Deployment `uid`, written and decoded leniently in 4c.5 Task 19a before the kgwbundle `v0.3.0` tag. They gate the clearance rule's acceptance (Task 23) and the release; Task 21's adapter reads them through kgwbundle and treats a missing value as `unknown`.

Global Constraints above apply, plus:
- No kgwbundle change and no writer change. Test-only seams in `internal/app` and `internal/bundleview` are allowed (Tasks 21, 23).
- Recorded and recomputed findings stay in separate fields; kgwctl renders Snellius's result and adds no finding logic (§15.1).
- Snellius is called only as §15.2 says: `frombundle.Input`, `offline.Run` with no `Registry` (the stock registry, §15.2a; never the embedding CLI's registry), the recorded findings flattened from the 4c.3 `DecodeCheck` result through the `CompareState` adapter, `offline.Compare` only for a usable report.
- An offline failure is a gap, never a crash, and never removes a 4c.3 section (§15.2).
- Exit codes change only by §15.6: 1 stays 1, 2 can become 1, 0 can become 1 or 2, nothing becomes 0. Every existing fixture keeps its exit code except `writer/downstream-collector` (0 → 2).
- Every offline gap also sets `coverage.verdict` to `incomplete`.
- Envelope changes are additive in `v1alpha2`; no existing value changes meaning; `docs/output.md` changes in the same task as the shape.
- Acceptance fixtures are writer-produced; hand-edited archives only test the adapter's mapping (D-161).
- In the live check, `--context` goes on cluster-facing calls only; `bundle analyze` runs with no kubeconfig.
- Tasks 22 and 24 touch more than 5 files (AGENTS §6); approval of D-043 covers it.

Review Focus for 4c.4:
1. A recorded 005 whose archived evidence shows a Ready controller: `cleared-offline` only for a stock producer (`module` and `registry: stock`) and the same controller UID, else `undecided-offline`; the exit code stays 1.
2. An `unusable` `compare`: never the legacy match; `undecided-offline` (and `new-offline` for the decided twin).
3. A Snellius error or panic: the `run` gap, one envelope, exit 2 when nothing else is found.
4. A clean capture: exit 0 with the unsupported branches visible; a downstream-collector bundle: an offline gap.
5. Selection coverage is a count: as many result installs decided both evaluated branches as the manifest selected; zero results, or two selections with one decided result, is a gap. Selection is shown as the capture-time fact on the `Found` entry, never as a label on a result install.
6. No downstream callback (detector, check, process source) is called offline; an install only a downstream detector finds reads as a `selection` gap; the stock controller 021 still decides.
6. The evaluated set equals the decided branches on `writer/clean`; a Snellius bump that changes it fails a test.

### Task 21: Offline adapter
**Files:** `internal/bundleview/offline.go` *(new)*, `offline_test.go` *(new)*, `view.go`, `recorded.go`; `internal/app/bundle_analyze.go`, `bundle.go` (pass the test runner to `analyze`), `export_test.go`.
- [ ] `bundleview.New` runs the chain of §15.2 with the stock registry: `frombundle.Input`, `offline.Run(ctx, in, offline.Options{})`, the adapter, `offline.Compare` when the report is usable. `analyze` does not take the `check` registry.
- [ ] First, `TestOfflineStockRegistry` through Cobra (`NewRootWithBundleHooks`): a stock build on `writer/clean` → exit 0, controller 021 and 005 `decided`; a build whose `Config.Registry` adds a detector, a check and a process source that record every call, on a capture whose install only that detector finds → no recorded call, and the install reads as a `selection` gap (exit 2 when nothing else is found).
- [ ] `decodeRecorded` keeps the `kgwbundle.CheckReport` from `DecodeCheck`; the adapter flattens its installs (no second decode). Per finding: `present` → key and reason; `absent` → empty; `unusable` → the fixed token. `TestRecordedAdapter` per state, including one `absent` finding in a current report, asserting the token does not parse as a comparison key (Compare returns `Key == ""`).
- [ ] Selection coverage of §15.3: the count of result installs with both evaluated branches decided against the number of selected installs. `recomputed.selection` lists the selected installs as captured, with the `Found` ID on a guaranteed bundle, and the `InstallDetection` reason once for the whole selection; no result install carries a selected label. `TestSelectionCoverage`: one selection, one decided result; zero results; two selections with one decided result; a pinned selection with a decided result and a competitor that could not check (no gap); ambiguous `Found` IDs (the reason shown once, coverage unchanged); a legacy bundle (no `Found`).
- [ ] Clearance rule of §15.2 step 4: a `cleared-offline` stays only for a producer with `module` `github.com/DuncanDoyle/kgwctl` and `registry: stock`, and a recorded install `uid` equal to the UID of the archived controller copy `install/<namespace>/<deployment>.yaml`; otherwise it is shown as `undecided-offline` with its `reason`. `TestClearanceProducer`: stock with the same UID (cleared); `registry: custom`; another module; `module` or `registry` missing or malformed (`unknown`); no producer (format 0, `v0.2.x`); stock with another UID (`subject not the same object`); stock without `uid` (`subject UID not recorded`). Each non-clearing case → `undecided-offline`; `changed`, `new-offline` and `undecided-offline` are not touched.
- [ ] No capture end → no `Run`, the `run` gap. The runner is a per-call option of `bundleview.New` (nil → `offline.Run`), not a package variable. `bundleTestHooks` gains `OfflineRun`, exposed through `internal/app/export_test.go` like the other hooks, and `newBundleAnalyzeCmd` passes it on. `TestOfflineRunError` and `TestOfflineRunPanic` in `bundleview` → the `run` gap with the reason, no panic escapes.
- [ ] `TestEvaluatedSetPinned`: on `writer/clean`, the decided branches are exactly `controller pods/not-ready` and `stuck rollouts/controller`. A comment on the list says to review it on each Snellius bump with a fixture for each promoted branch (§15.4).
- [ ] `make -C <worktree> test` green.

### Task 22: View fields, offline gaps, verdict, exit codes
**Files:** `internal/bundleview/offline.go`, `coverage.go` (gap kind `offline`, verdict), `view.go` (`HasFinding`, `ExitCode`), tests.
- [ ] `Analysis.Recomputed` and `Analysis.Differences` with the §15.5 fields; recomputed findings mapped from `health.Finding` with `evidence` through the `check` projection (`internal/view/check.go:345-350`, shared, not copied), no next steps; `differences` omitted when not compared, `[]` when compared with none.
- [ ] Gap kind `offline` with the three subjects of §15.6, `run`, `selection` and `adapter-rejections` (`adapter-rejections` from `Input.Rejections` only; run notes shown in `recomputed.coverage`); the verdict is computed after the offline gaps are added (`coverage.go:281` today finalizes it earlier).
- [ ] `notEvaluated`: `offline-checks` when the run did not run; `offline-branches-unsupported` in its place when it ran.
- [ ] `HasFinding` counts recomputed warning and error findings; a cleared or undecided recorded finding still counts.
- [ ] `TestExitCodesUnchanged`: for every fixture under `testdata/conformance` (writer, reader, payload), the 4c.4 exit code equals the 4c.3 exit code in a table in the test, except `writer/downstream-collector` (0 → 2, gap `selection`: no decided result).
- [ ] Exit tests: `writer/clean` → 0 with unsupported branches `could-not-check` in `recomputed`; a recomputed error with no usable report → 1; a recomputed error beside a 4c.3 gap → 1 with `verdict: incomplete`; an offline gap alone → 2; a recorded warning beside the `run` gap → 1; the only selected install's evaluated branch could not check → 2; zero result installs → 2; two selections with one decided result → 2; one selection, one decided result and a competitor that could not check → no gap; an adapter rejection on an otherwise complete hand-made input → 2.

### Task 23: Acceptance fixtures
**Files:** `internal/app/bundle_check_test.go`, `bundle.go` (test-only `Workers` and `BeforeCollector` in `bundleTestHooks`), `testdata/check/*.yaml`, kgwbundle `testdata/conformance/writer` (fixtures written through `KGWBUNDLE_CONFORMANCE_DIR`, no kgwbundle code change).
- [ ] `bundleTestHooks` gains `Workers` (passed to `RunOptions.Workers`, `internal/bundle/run.go:18`) and `BeforeCollector func(name string)`; production leaves both zero.
- [ ] `writer/check-005-cleared` (behind Task 19a): one worker; `BeforeCollector("check")` updates the controller Deployment's `/status` to not Ready (generation and UID unchanged). Assert: the archived `install/` and `workloads/` copies agree on `resourceVersion` and UID and show Ready; the recorded report holds KGWUI-005 with `compare` `present` and the install `uid` equal to that UID; `bundle analyze` reports `cleared-offline` on its key, and exits 1.
- [ ] `writer/check-005-replaced` (behind Task 19a): as above, but the hook deletes the controller Deployment and creates one with the same name, not Ready (a new UID). Expect: the same comparison key, the install `uid` differs from the archived copy's → `undecided-offline`, `reason: subject not the same object`, never `cleared-offline`; exit 1.
- [ ] `writer/check-021-downstream` (behind the producer prerequisite): a downstream test main with the stock detector and a custom process source records the controller 021; its Deployment is Ready for the evidence reads (one worker, as above), so the stock run decides 021 clean → `undecided-offline`, `reason: producer not stock`, never `cleared-offline`; exit 1 from the recorded warning. The report records `registry: custom` and the downstream module.
- [ ] `writer/check-compare` (exists): no difference for 005; exit 1 unchanged.
- [ ] `writer/check-021-controller`: `Progressing=False`, reason `ProgressDeadlineExceeded`, one ready replica, `observedGeneration == generation`. Expect: recorded 021 with `compare` `present`; recomputed 021 decided with the exact same key and reason; no difference; exit 1. No Pod evidence is expected: on `v0.10.0` it needs a complete cluster-wide Pod list (§15.5). The evidence projection is tested on its own in `bundleview` with a recomputed `health.Finding` that carries `Facts` (same JSON as `check`). Variant `observedGeneration < generation`: the live check still records 021 (`pkg/process/kube.go:116`); offline 005 and 021 could not check (`controller Deployment status not current`); offline gaps, exit 1.
- [ ] Comparison classes: the reverse of the cleared case (the controller not Ready for the evidence reads, `BeforeCollector("check")` sets it Ready, so the valid report has no 005) → `new-offline`, exit 1; a hand-edited `check-compare` copy with another reason token, same severity → `changed`; a copy whose evidence facts differ, key, severity and reason equal → no difference. JSON and YAML: `differences` omitted (report unusable) and `[]` (`writer/clean`).
- [ ] Adapter cases on hand-edited copies of `writer/clean` and `writer/check-compare`: a rewritten key, `compare: null`, no key, a wrong-typed key → `undecided-offline` with `Key == ""`, and `new-offline` for the decided 005 on `check-compare`.
- [ ] Older captures, made once with the released binaries on kind `kgwctl-live` (`--context` on every `kubectl` and `kgwctl bundle` call) and checked in with their producing version:
  - `writer/v0.2.0-controller-down`: kgwctl `v0.2.0`, controller scaled to 0 → recorded 005 `absent`, recomputed 005 same severity → `undecided-offline`, exit 1. A hand-edited `writer/clean` with a legacy 005 and no producer fields → `undecided-offline`, `reason: producer not stock`, never `cleared-offline`.
  - `writer/v0.2.0-projected-token`: kgwctl `v0.2.0`, controller Deployment template with a projected `serviceAccountToken` volume, so `expirationSeconds` is a string in the archive → Snellius rejects the Deployment, the result has no install, the §15.6 rule-2 gap, never exit 0 (exit 2 when nothing else is found).
  - `writer/v0.1.1-controller-down`: kgwctl `v0.1.1` (format 0), controller scaled to 0, so its report holds a real 005 → `missing-input` gaps kept, both branches could not check, the 005 `undecided-offline`, never `cleared-offline`.
  - `writer/v0.2.x` (exists, no findings): the run decides both branches without the 4c.5 facts.
- [ ] Selection, writer-produced: `--install` on a cluster with two stock installs (the pinned controller decides both branches, the other shows "could not check" for both, no gap, exit unchanged). The capture for `TestOfflineStockRegistry`: a downstream test main whose detector alone finds its install (the install reads as a `selection` gap).
- [ ] Writer to analyzer, behind the 4c.5 number fix: the controller Deployment template has a projected `serviceAccountToken` volume → both branches decide (red before the fix: both blocked; green after).
- [ ] Failure at the CLI boundary, through Cobra with `BundleTestHooks.OfflineRun` per invocation: on `writer/clean` a runner returning an error, one that panics, and a manifest without a capture end → one envelope, `recomputed.ran: false`, the `run` gap, every 4c.3 section unchanged, exit 2; on `writer/check-compare` → exit 1.

### Task 24: Output and docs
**Files:** `internal/print/bundle.go`, `internal/app/testdata/bundle-analyze/*`, `docs/output.md`, `README.md`.
- [ ] Text sections "Findings recomputed offline" and "Differences" (§15.5); notes grouped by reason; evidence shown; text through `print.Clean`.
- [ ] Closing summary (`analysisSummary`, `internal/print/bundle.go:472`) counts recomputed warning and error findings, so a recomputed-only exit 1 never ends with "No findings".
- [ ] `docs/output.md`: `Recomputed`, `RecomputedInstall`, `RecomputedFinding`, `Difference`, the `offline` gap kind, the new exit clauses and precedence, `offline-branches-unsupported`.
- [ ] Goldens regenerated for every fixture, text, JSON and YAML, with `recomputed.snellius` normalized; a separate test asserts it equals `offline.Version()`. Each golden diff is read: only `recomputed`, `differences`, offline gaps, the verdict where an offline gap adds one, `notEvaluated`, the two text sections and the summary change; `writer/downstream-collector` shows `verdict: incomplete`.

### Task 25: Bounds, live check, release preparation (waits on the 4c.5 number fix)
**Files:** `internal/app/bundle_analyze_memory_test.go` *(new)*, `hack/live-check.sh`, release notes draft.
- [ ] End-to-end heap: a writer-shaped capture of 5 000 HTTPRoutes, 5 000 Services and 5 000 EndpointSlices that reaches snapshot assembly; measure `bundle analyze` from read through JSON output; peak under 512 MiB (§15.8); record the number in the test. Over budget: stop and go to the owner.
- [ ] `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`: `ANALYZE_EXIT` also counts recomputed warning and error findings and reads the offline gaps through `coverage.verdict`; `--context` on `kubectl` and `kgwctl bundle` only, `bundle analyze` with `KUBECONFIG=/nonexistent` as today. Healthy capture: `recomputed.ran`, both evaluated branches `decided`. Controller scaled to 0: recorded and recomputed 005 match (`scaled-to-zero`), no difference, exit 1; scale back.
- [ ] Release preparation only: kgwctl's next minor ships 4c.4 together with the 4c.5 fields (owner, O8). It waits on the 4c.5 number fix, kgwbundle `v0.3.0` tagged and pinned (no `replace`), and the release gate (AGENTS §23). No tag, no merge, no issue in this sub-phase.

## Sub-phase 4c.5 — Bundle writer fields (D-042; design §14)

r13, 2026-12-09 (takes the Codex reviews [`reviews/4c.5-design-codex.md`](reviews/4c.5-design-codex.md) to [`-r13`](reviews/4c.5-design-codex-r13.md)). Approved by the owner 2026-12-10, including Task 17 above the 5-file guardrail (design §14.12). Global Constraints above apply, plus:
- Format additions are additive; `formatVersion` stays `1`; a fact is present only with its guarantee in `Manifest.Guarantees` (§14.2).
- A missing, cut, malformed or unproven new fact reads unknown in kgwbundle and in `bundle analyze`, never "none" (§14.2, §14.3).
- `pkg/bundle` does not change; the list and read-window seam is internal (§14.3).
- Redaction changes only for booleans under credential-named keys (O7) and for a reviewed list of typed Pod and Deployment fields (O7a, design §14.5: projected token `expirationSeconds`, Secret file modes, resource quantities); other numbers and header-pair values stay masked.
- `bundle analyze` verdicts and exit codes of existing fixtures do not change.

Review Focus for 4c.5:
1. A built-in list that succeeds empty: `complete`, `listed: 0`, no item; the reader proves the domain empty only with every check of §14.3. An empty custom-resource list proves nothing.
2. A record cut from the manifest after its list was `complete`: the reader says not proven.
3. Seal while a list page is in flight, or after page 1 returned a continuation token: `failed`, `in-flight`; only `no-body` allows a fallback read.
6. A non-empty route list whose `Keep` excluded nothing: `complete`, so KGWUI-004 can qualify.
4. `--install` on a cluster with two installs: `Found` has both, with scopes.
5. A Deployment with `automountServiceAccountToken: false`: the member decodes as a Deployment; a numeric `spec.password` is still masked.

### Task 14: kgwbundle wire types, guarantees, validation
**Repo:** kgwbundle. **Files:** `manifest.go`, `metadata.go`, a new `lists.go`, tests, `doc.go` (the numeric contract of §14.8).
- [ ] Types and constants of §14.2–14.6: `ListOutcome` (with `version`, `resource`, `listKind`, `domain`, `shape`, `filters`, `bodyReceived`, `members`, per-namespace `excluded`), `ListStatus`, `Observed`, `Item.List`, `Item.Observed`, `Manifest.Lists`, `ListsOmitted`, `Guarantees` (`lists`, `install-detection`, `labels-marked`), `Scope.Detection` (with `observed` and `rejected`), `Scope.Found` (with Deployment UID and controller-name claims), `FoundOmitted`, `DiscoveryScope.SelectorsClipped`, `LabelRewritten`.
- [ ] Metadata validation of the new fields and counters; a malformed field makes only that fact unknown.
- [ ] `(*Bundle).Lists()`: valid outcomes and, per outcome, its committed usable members; arithmetic, required success fields, identity per shape and item references of §14.3; the reader rule for competitors of §14.6. Empty-list proof only for the explicit built-in identities of §14.3 (group, version, resource, domain), one shared function; every other empty list reads unknown; tests with an empty `HTTPRouteList` and an empty `pods` list.
- [ ] `(*Bundle).ReadWindow(path)` per §14.4.
- [ ] Hostile fixtures and format-0 / `v0.2.x` expectations of §14.10.

### Task 15: kgwbundle `DecodeCheckFindings` and shared Check validation
**Repo:** kgwbundle, then kgwctl `internal/bundleview`. **Files:** `cluster.go`, a new `check.go`; `recorded.go`, `checkshape.go`.
- [ ] Move the Check report validation into kgwbundle; `bundle analyze` calls it; its goldens do not change.
- [ ] `RecordedFinding` with `CompareState` (`present`, `absent`, `unusable`) and `DecodeCheckFindings(b)`; a bad `compare` gives `unusable` and never invalidates the report or the finding.
- [ ] Tests: format-0 report, `v0.2.x` report, report with `compare`, rewritten key, `compare: null`, a `compare` without key, a wrong-typed key (all `unusable`, finding and verdict kept), invalid report, missing report; with the Snellius release candidate, `offline.Compare` gives `undecided-offline` for a rewritten key and the legacy fallback for a genuine legacy report.

### Task 16: Redaction: booleans, label guarantee, selectors, fidelity
**Files:** `internal/redact/walk.go`, `internal/bundle/manifest.go` (selector clipping), tests.
- [ ] Booleans under credential-named keys keep their value in `walker.literal` (`walk.go:125`); header-pair literals unchanged.
- [ ] Regression test through the writer: a Deployment and a ServiceAccount with `automountServiceAccountToken: false` keep booleans (fails before the fix); a numeric `spec.password` and a boolean in a sensitive header pair stay masked.
- [ ] Guarantee tests: key-name, header-pair and pattern rules on a `metadata.labels` value leave the marker; no rule removes a label key; `labels-marked` in `Guarantees`.
- [ ] Selector clipping counted in `selectorsClipped`; a discovery scope with an omitted, clipped or marked selector is unusable as a whole. First check that the writer never records a nil selector as an alternative; `"<none>"` reads as match-all, `"<error>"` makes the scope unusable.
- [ ] Fidelity test (§14.9) over the object fixtures.

### Task 17: List outcomes and read windows in the writer
**Files:** `internal/bundle` (sink, staging, commit, writer, manifest, footers), `internal/bundle/collect` (resources, workloads, install, api, metrics, logs, proxyadmin), tests. Over the 5-file guardrail (AGENTS §6); approval of D-042 covers it.
- [ ] Internal list seam on the writer's sink, and a wrapping `RoundTripper` on the listing client that records status and body bytes per request (`bodyReceived`); outcomes registered before the request, updated per page, frozen at seal under the writer's lock.
- [ ] `members` fixed before the sink calls, placement counted against it (member loss wins); `written` counted at placement; each raw page body checked before decoding (`items` an array, `metadata.continue` absent or a string, `apiVersion` as requested, `kind` per §14.3, raw item kinds checked before normalization; the envelope kind recorded as `listKind`); LIST error records name their outcome; status rules of §14.3, including `filters` and per-namespace `excluded`.
- [ ] Every LIST site in §14.3; GETs, logs, metrics, dumps and stats carry windows ending at the last body byte.
- [ ] Bounding of `Lists`; `Guarantees` kept in the minimal and placeholder manifests.
- [ ] Writer fixtures of §14.10 for lists, seal timing and windows, each with its reader expectation; manifest bytes old against new.

### Task 18: Install completeness
**Files:** `internal/app/bundle_scope.go`, `bundle.go`, `internal/bundle/manifest.go`, tests.
- [ ] First a test that detection runs cluster-wide under `-n`; if not, stop and amend §14.6.
- [ ] `Scope.Detection` (status from `load.Result.Inputs`, reason, `observed`, `rejected` count) and `Scope.Found` with the facts of §14.6 (Deployment identity and generations, Pod selector, claims, scope and its source (`pod`, `template`, `assumed`, `provider`), the Pods the loader held, every Pod watch selector that fed detection); no stability verdict; bounding with `FoundOmitted`; `install-detection` in `Guarantees`.
- [ ] Tests: two installs under `--install` with disjoint scopes, overlapping scopes with different and with the same controller names; a rejected candidate; an unavailable detector input; a Deployment mid-rollout at detection; a Deployment whose Pods fall outside every watch selector; a Pod seen only through another detector's watch; a provider-supplied scope; still loading; install list denied.

### Task 19: Comparison data in the check report (waits on Snellius `v0.10.0`)
**Files:** `go.mod`, `internal/view/check.go`, `internal/bundleview/checkshape.go`, goldens.
- [ ] Require Snellius `v0.10.0`; `CheckFinding.Compare {key, reason}` from `health.Finding.Compare`.
- [ ] `check -o json` and `check/check.json` goldens reviewed; a writer capture with a recorded KGWUI-005 becomes a conformance fixture, asserting its exact key and reason survive the archive.

### Task 19a: Producing build and subject UID in the check report (O14, approved by the owner 2026-12-12)
Approved with O14 (option 1: producer fields and the install UID). Runs before Task 20's tag. Across both repos it touches more than 5 files (AGENTS §6); approving O14 covers it.
**Files:** `pkg/cli/cli.go`, `internal/app/root.go`, `internal/app/bundle_check.go`, `internal/view/check.go` (install ref), kgwbundle `cluster.go`, `check.go`, tests.
- [ ] `cli.WithRegistry` marks the registry origin; `app.Config` carries `registry: stock|custom` to the check collector. A root built without `WithRegistry` is `stock`.
- [ ] `check/check.json`: `producer.module` from `debug.BuildInfo.Main.Path` (through the existing `BuildInfo` test hook) and `producer.registry`; each install gains `uid`, the controller Deployment UID the live check resolved. Bundle-only, like `producer`: `check -o json` does not change.
- [ ] kgwbundle: `Producer.Module`, `Producer.Registry` and `CheckInstall.UID`, decoded leniently. Missing or malformed (wrong type, empty, an unknown registry value) → `unknown`; the recorded report stays usable and its verdict and exit code do not change.
- [ ] Tests: a stock capture (`module` `github.com/DuncanDoyle/kgwctl`, `registry: stock`, `uid` equal to the archived controller copy's); a custom capture through `NewRootWithBundleHooks` with `Config.Registry` (`registry: custom`); a downstream test main (its own `module`); hand-edited reports with each field missing or malformed (`unknown`, report usable, verdict unchanged); format-0 and `v0.2.x` reports (`unknown`). Goldens of `check/check.json` reviewed.

### Task 20: Coverage, contract fixture, kgwbundle `v0.3.0`
- [ ] `bundle analyze` coverage shows list outcomes that are not proven, and unknown facts; existing verdicts and exit codes asserted unchanged.
- [ ] The KGWUI-024 contract fixture with its full evidence list and its control, and the downstream-collector fixture (§14.10).
- [ ] Conformance fixtures regenerated from the writer; parity expectations updated.
- [ ] Release gate for kgwbundle `v0.3.0` (AGENTS §23), pin, E16 update, `cross-repo` notice to Snellius after the tag.
