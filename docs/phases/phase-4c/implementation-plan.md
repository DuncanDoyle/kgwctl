# Phase 4c — Bundle analysis: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

r5, 2026-11-29. Status: draft, waiting for the owner. r2–r5 take the Codex design reviews ([`reviews/design-codex.md`](reviews/design-codex.md), [`-r2`](reviews/design-codex-r2.md), [`-r3`](reviews/design-codex-r3.md), [`-r4`](reviews/design-codex-r4.md)).

**Goal:** `kgwctl bundle analyze <archive>` reads a bundle offline through a shared format module, shows coverage, the recorded check report and per-replica listener evidence; `kgwctl bundle` writes a versioned format with the inputs the checks need and optional alert context; 4c.4 adds the Snellius offline recompute.

**Architecture:** the format module (`kgwbundle`, working name, design §4) holds the wire types, format metadata handling, the reconciling safe reader and the evidence and redaction rules. kgwctl's writer keeps its `pkg/bundle` collector types and converts to the wire types when it writes the manifest (DD-2). `internal/bundleview` *(new)* builds the `BundleAnalysis` view from the reader result. `internal/app/bundle_analyze.go` *(new)* is the command.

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
5. Alert time after capture start (clock skew or a wrong flag): a negative gap, shown as "before the alert", with no "may not explain" note.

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
- [ ] Limits (§4.4, R3): symlink, hardlink, `..`, second root, case-insensitive duplicate, file/folder clash, member over the 64Mi payload cap or its metadata ceiling, total over cap, more than 200 000 logical entries (PAX headers not counted), gzip bomb, trailing data, a second gzip stream, YAML alias bomb, JSON depth 10 000: each returns an error naming the rule; nothing is written to disk. Same results through a pipe (stdin).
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

## Sub-phase 4c.2 — Bundle additions and alert context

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

### Task 8: Alert flags
**Files:** `internal/app/bundle.go`, tests.
- [ ] `--alert-time` (RFC 3339), `--alert-code`, `--alert-install` (`ns/name`), `--alert-cluster`; each ≤256 printable bytes, pattern-redacted; invalid input → exit 2 before collection.
- [ ] Manifest `alert` absent without flags; present with each set field.

### Task 9: Module v0.2.0
- [ ] The module's wire types and reader expose the 4c.2 fields (alert, served kinds, CRDs, producer); tag `v0.2.0`; kgwctl pins it; E16 update in the program file.

## Sub-phase 4c.3 — `bundle analyze`

### Task 10: View and header
**Files:** `internal/bundleview/view.go`, `header.go`, tests.
- [ ] R4; R5 on both sides of +5 minutes and for a negative gap (Review Focus 5).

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

## Sub-phase 4c.4 — Offline recompute (waits on O2)

Planned when the Snellius offline API is designed. Content: the writer accounting of design §5.2 (list outcomes from attempt to placement, observation times), a module minor and E16 update, §7 requirements, R12, the `recomputed` and `differences` fields, fixtures for KGWUI-023, 024, 004 and a `cleared offline` case with independent expectations, parity with Snellius on the conformance fixtures, then the Phase 4c close.
