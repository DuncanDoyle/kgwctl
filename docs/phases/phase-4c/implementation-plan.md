# Phase 4c — Bundle analysis: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

r2, 2026-11-29. Status: draft, waiting for the owner. r2 takes the Codex design review ([`reviews/design-codex.md`](reviews/design-codex.md)).

**Goal:** `kgwctl bundle analyze <archive>` reads a bundle offline through a shared format module, shows coverage, the recorded check report and per-replica xdsview evidence; `kgwctl bundle` writes a versioned format with the inputs the checks need and optional alert context; 4c.4 adds the Snellius offline recompute.

**Architecture:** the format module (`kgwbundle`, working name, design §4) holds the wire types, the reconciling safe reader and the replica evidence rule. kgwctl's writer keeps its `pkg/bundle` collector types and converts to the wire types when it writes the manifest (DD-2). `internal/bundleview` *(new)* builds the `BundleAnalysis` view from the reader result. `internal/app/bundle_analyze.go` *(new)* is the command.

**Tech Stack:** Go 1.26, cobra, client-go v0.36.x, Snellius v0.9.0 (the offline-API release for 4c.4), xdsview v0.7.3, the new format module (stdlib plus a YAML package).

**Spec:** [`design.md`](design.md) (r2). §n, DD-n and Rn refer to it.

## Global Constraints

- No Kubernetes API request and no kubeconfig in `bundle analyze` (§3.1).
- Absent, denied, skipped, failed, truncated, inconsistent, unlisted, excluded and identity-unverified data are never reported as clean or used as evidence (§1, §4.2, R6, R7).
- Exit codes follow §3.3's precedence; the coverage verdict is in JSON for every exit code.
- No finding logic in kgwctl: recorded findings are shown as written; recomputed findings come only from the Snellius offline API (§1, §7).
- The clock never advances in offline analysis (§7).
- The archive is untrusted: no extraction to disk; §4.3 limits on a path and on stdin.
- `-n` still bounds every collector; additions stay inside the capture boundary (§5.1).
- `pkg/bundle` stays source-compatible: same types, `ValidatePath`, `ErrInvalidPath` (DD-2, D-009). Existing `manifest.json` bytes change only by added fields.
- Recorded and recomputed findings stay in separate lists (§6.3).
- No vendor or edition names (D-004); say "downstream build". Public repo.
- Goldens are reviewed, not just regenerated.
- Every task ends with `make -C <worktree> test` green; the format module with `go test -race ./...` in its repo.
- Code comments 1–2 lines; Go doc comments on exported identifiers.
- Scratch files only in `.agents-tmp/`; no `cd` in compound commands; every `kubectl`/`helm` call passes `--context`/`--kube-context`.

## Review Focus

1. A `v0.1.1` bundle (format `0`): analyze reads it and lists the missing inputs, without failing or calling it clean.
2. A config dump dropped at its 64Mi cap, and a dump whose route config names were redacted: no `rds-missing` claim for either replica.
3. A bundle captured with only the reader role (logs and port-forward denied): exit 2 with coverage gaps, not 0.
4. A Pod restarted during capture (identity changed, new UID): its evidence is not joined to the new Pod.
5. Alert time after capture start (clock skew or a wrong flag): a negative gap, shown as "before the alert", with no "may not explain" note.

---

## Sub-phase 4c.1 — Format module and reader (waits on O1)

### Task 1: Module skeleton and wire types
**Files:** new repo `kgwbundle`: `go.mod`, `LICENSE`, `README.md`, `doc.go`, `manifest.go`, `status.go`, `path.go`. kgwctl: `internal/bundle/manifest.go` (conversion), a downstream fixture under `pkg/bundle/testdata/downstream/`.
**Interfaces:** produces wire types `kgwbundle.Manifest`, `Item`, `Source`, `Replica`, `Container`, `ItemStatus`, `CollectorStatus`, `Scope`, `Install`, `DiscoveryScope`, `Window`, `Exclusion`, path constants, `FormatVersion = 1`. Plain fields: `UID string`, `Phase string`, `Operation string` (DD-2).
- [ ] Test: a manifest written by kgwctl `v0.1.1` (fixture from kind) decodes into the wire types with `FormatVersion == 0`; re-encoding gives the same JSON.
- [ ] kgwctl converts its manifest to the wire types at write time; `pkg/bundle` is unchanged.
- [ ] The downstream fixture (typed `Source`/`Replica` fields, `ValidatePath`, `errors.Is(err, ErrInvalidPath)`) compiles in `make test`.
- [ ] Minimal and placeholder manifests (`manifest.go:299`, `footers.go:38`) carry `formatVersion`.
- [ ] `manifest.json` goldens change only by `formatVersion: 1`.

### Task 2: Reconciling reader
**Files:** `kgwbundle/reader.go`, `reconcile.go`, tests, `testdata/`.
**Interfaces:** `func Read(r io.Reader, opts ReadOptions) (*Bundle, error)`; `ReadOptions{MaxTotal int64}`; `Bundle.Manifest()`, `Bundle.Records(path) []Record`, `Bundle.Committed(path) (Record, []byte, bool)`, `Bundle.Unlisted() []string`, `Bundle.Collectors()`, `Bundle.Truncated()`; `Record` carries status, reason, truncated, `Consistent`, source.
- [ ] Reconciliation (§4.2): an `ok` and a `dropped` record for one path → both returned, the `ok` one committed; an `ok` record without its member or with a different size → `Consistent == false`, not committed; a member without a record → `Unlisted`.
- [ ] Limits (§4.3, R3): symlink, hardlink, `..`, second root, case-insensitive duplicate, file/folder clash, member over its class cap, unknown member over the "other" cap, total over cap, gzip bomb, trailing data, a second gzip stream, YAML alias bomb, JSON depth 10 000: each returns an error naming the rule; nothing is written to disk. Same results through a pipe (stdin).
- [ ] Class caps equal kgwctl's payload and footer caps; a test pins the values.
- [ ] A text member ending with the `[kgwctl: truncated: …]` line reports `Truncated`.
- [ ] A newer major format → `ErrFormatTooNew` (R2).

### Task 3: Legacy mapping, evidence rule, conformance fixtures
**Files:** `kgwbundle/legacy.go`, `evidence.go`, `testdata/conformance/*`.
**Interfaces:** `Bundle.Missing() []string` (format 0); `func DumpEvidence(b *Bundle, replica Replica) (Dump, Reason)` implementing §6.4: usable or not with the reason, `EndpointsCaptured`, `RouteConfigKeysTrusted`.
- [ ] Format `0` lists the inputs format `1` adds (§5.1).
- [ ] `DumpEvidence`: not committed, inconsistent, truncated, UID mismatch, identity not verified → unusable with the reason; `--no-endpoints` → `EndpointsCaptured == false`; a pattern hit on route config names or `route_config_name` in `redactions.json`, or a missing footer entry → `RouteConfigKeysTrusted == false`.
- [ ] Writer-produced fixtures with expected JSON summaries: clean, reader role only, rejected listener, `rds-missing`, redacted route config names, `--no-endpoints`, a dropped oversize dump, a truncated `ok` log, identity changed, a cut manifest, `v0.1.1`.

### Task 4: Release and register the module; xdsview v0.7.3
- [ ] Tag `kgwbundle` `v0.1.0`; kgwctl pins the tag (no `replace`).
- [ ] Program file: E16 names the module and version (its own commit in kgateway-tooling, after the owner's O1 decision).
- [ ] Bump xdsview to `v0.7.3`; goldens unchanged; close kgwctl#19 with the commit.

## Sub-phase 4c.2 — Bundle additions and alert context

### Task 5: Namespaces, EndpointSlices, backend Services
**Files:** `internal/bundle/collect/workloads.go`, `internal/app/bundle_scope.go`, tests.
- [ ] Namespace name and labels for every namespace the run collects from.
- [ ] EndpointSlices and Services in the namespaces the existing workload selection already includes (`bundle_scope.go:206`), within the `-n` bound.
- [ ] Tests: without `-n`, a cross-namespace backend's Services and EndpointSlices are collected; with `-n`, they are not, and the manifest records "outside the run's bound"; redaction tests still pass.

### Task 6: Served kinds, CRD metadata, evidence outcomes
- [ ] `cluster/served.json`: group, version, resource, kind, namespaced, plus discovery failures.
- [ ] `cluster/crds.json`: Gateway API CRD names, served versions, bundle-version and channel annotations.
- [ ] Manifest evidence outcome per kind and namespace: `none found` only for a successful list with no exclusions and no dropped writes, `partial` with counts otherwise; bounded with omitted counts.

### Task 7: Check-report producer and redaction rule
- [ ] `check/check.json` adds `producer: {kgwctl, snellius}` (additive; the `Check` golden updates).
- [ ] The conservative rule of §5.5 as a format-module helper: `UnreliableMessages(b, path) bool`. No change to what is redacted.

### Task 8: Alert flags
**Files:** `internal/app/bundle.go`, tests.
- [ ] `--alert-time` (RFC 3339), `--alert-code`, `--alert-install` (`ns/name`), `--alert-cluster`; each ≤256 printable bytes, pattern-redacted; invalid input → exit 2 before collection.
- [ ] Manifest `alert` absent without flags; present with each set field.

## Sub-phase 4c.3 — `bundle analyze`

### Task 9: View and header
**Files:** `internal/bundleview/view.go`, `header.go`, tests.
- [ ] R4; R5 on both sides of +5 minutes and for a negative gap (Review Focus 5).

### Task 10: Coverage
- [ ] R6, R7: item records, collectors, exclusions, evidence outcomes, cut manifest, unlisted and inconsistent members, `Missing()` for format 0 (Review Focus 1, 3, 4).
- [ ] `notEvaluated`: before 4c.4, the offline checks.

### Task 11: Recorded report and proxies
- [ ] R8, R9: the saved `Check` as written, with its `incomplete` flag and producer.
- [ ] R10, R11 through `DumpEvidence` and `internal/proxyview`: usable dumps parsed with `model.CaptureComplete`; endpoint-dependent warnings unknown without endpoints; `rds-missing` only with trusted keys; convergence `unknown` (Review Focus 2).

### Task 12: Command, output, exit codes
**Files:** `internal/app/bundle_analyze.go`, `internal/print`, goldens, `docs/output.md`, README.
- [ ] `bundle analyze <archive>|-`, `-o text|json|yaml`, `--max-size`; no kubeconfig loaded (test with an unreadable `KUBECONFIG`).
- [ ] `BundleAnalysis` envelope; text sections per §6.2.
- [ ] Exit codes per §3.3: a test per row, including R2 and R3 with empty stdout, a finding plus a gap (exit 1, gap in JSON), info-only (not 1), `rds-missing` without a rejected listener (1).
- [ ] Goldens on the conformance fixtures, text, JSON and YAML.
- [ ] `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`.
- [ ] Release `v0.2.0` after CI on the commit is green (O3).

## Sub-phase 4c.4 — Offline recompute (waits on O2)

Planned when the Snellius offline API is designed. Content: §7 requirements, R12, the `recomputed` and `differences` fields, fixtures for KGWUI-023, 024 and 004 with independent expectations, parity with Snellius on the conformance fixtures, then the Phase 4c close.
