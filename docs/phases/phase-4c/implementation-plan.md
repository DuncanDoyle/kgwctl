# Phase 4c — Bundle analysis: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

r1, 2026-11-29. Status: draft, waiting for the Codex review and the owner.

**Goal:** `kgwctl bundle analyze <archive>` reads a bundle offline through a shared format module, shows coverage, the recorded check report and per-replica xdsview evidence; `kgwctl bundle` writes a versioned format with the inputs the checks need and optional alert context; 4c.4 adds the Snellius offline recompute.

**Architecture:** the format module (`kgwbundle`, working name, design §4) holds the wire types and the safe reader. kgwctl's writer (`internal/bundle`, `pkg/bundle`) writes through those types. `internal/bundleview` *(new)* builds the `BundleAnalysis` view from the reader result. `internal/app/bundle_analyze.go` *(new)* is the command.

**Tech Stack:** Go 1.26, cobra, client-go v0.36.x, Snellius v0.9.0 (v0.11.0 or the offline-API release for 4c.4), xdsview v0.7.3, the new format module.

**Spec:** [`design.md`](design.md) (r1). §n and Rn refer to it.

## Global Constraints

- No Kubernetes API request and no kubeconfig in `bundle analyze` (§3.1).
- Absent, denied, skipped, failed, truncated, identity-changed and out-of-scope data are never reported as clean (§1, R6, R7, R14).
- No finding logic in kgwctl: recorded findings are shown as written; recomputed findings come only from the Snellius offline API (§1, §7).
- The clock never advances in offline analysis (§1, §7).
- The archive is untrusted: no extraction to disk, caps and path rules from §4.2.
- Recorded and recomputed findings stay in separate lists (§6.3).
- No vendor or edition names (D-004); say "downstream build". Public repo.
- Existing bundle paths keep their meaning; `pkg/bundle` stays source-compatible for downstream collectors (D-009, §4.1).
- Goldens are reviewed, not just regenerated.
- Every task ends with `make -C <worktree> test` green; the format module with `go test ./...` in its repo.
- Code comments 1–2 lines; Go doc comments on exported identifiers.
- Scratch files only in `.agents-tmp/`; no `cd` in compound commands; every `kubectl`/`helm` call passes `--context`/`--kube-context`.

## Review Focus

1. A `v0.1.1` bundle (format `0`): analyze must read it and list the missing inputs, not fail or call it clean.
2. A bundle where `ok` items are truncated (config dump at its 64Mi cap): no `rds-missing` claim for that replica.
3. A bundle captured with only the reader role (logs and port-forward denied): exit 2 with coverage gaps, not 0.
4. A Pod restarted during capture (`identity: changed`): its evidence is not joined to the new Pod.
5. Alert time after capture start (clock skew or a wrong flag): the gap is shown as negative, with no "may not explain" note *(inferred)*.

---

## Sub-phase 4c.1 — Format module and reader (waits on O1)

### Task 1: Module skeleton and moved types
**Files:** new repo `kgwbundle`: `go.mod`, `LICENSE`, `README.md`, `manifest.go`, `status.go`, `path.go`, `types.go`, `doc.go`. kgwctl: `pkg/bundle/*.go` (aliases), `internal/bundle/manifest.go`.
**Interfaces:** produces `kgwbundle.Manifest`, `Item`, `ItemStatus`, `CollectorStatus`, `Source`, `CaptureIdentity`, `Scope`, `Install`, `DiscoveryScope`, `Window`, `Replica`, `Container`, `ExcludeReason`, path constants, `ValidatePath`, `FormatVersion = 1`.
- [ ] Copy the types with their JSON tags unchanged; add `FormatVersion int \`json:"formatVersion,omitempty"\`` to `Manifest`.
- [ ] Test: a manifest written by kgwctl `v0.1.1` (fixture from kind) decodes, with `FormatVersion == 0`.
- [ ] kgwctl: `pkg/bundle` aliases the moved types (`type Source = kgwbundle.Source`, …); `internal/bundle` uses `kgwbundle.Manifest`.
- [ ] `make test` green; the `manifest.json` goldens change only by `formatVersion: 1`.

### Task 2: Safe reader
**Files:** `kgwbundle/reader.go`, `reader_test.go`, `testdata/`.
**Interfaces:** `func Read(r io.Reader, opts ReadOptions) (*Bundle, error)`; `ReadOptions{MaxTotal int64}`; `Bundle.Manifest`, `Bundle.Item(path) (Item, bool)`, `Bundle.Open(path) ([]byte, ItemState, error)` where `ItemState` carries status, truncated and identity.
- [ ] Tests (R3): symlink, hardlink, `..`, second root, case-insensitive duplicate, file/folder clash, member over cap, total over cap, gzip bomb (1 KiB → >MaxTotal), YAML alias bomb, JSON depth 10 000: each returns an error naming the rule, and nothing is written to disk.
- [ ] Per-member caps equal kgwctl's writer caps (`internal/bundle/stage.go:40-44`); the test pins the values.
- [ ] Truncation: a member ending with the `[kgwctl: truncated: …]` line reports `Truncated`.
- [ ] Newer major format → `ErrFormatTooNew` (R2).

### Task 3: Legacy mapping and conformance fixtures
**Files:** `kgwbundle/legacy.go`, `testdata/conformance/*`.
- [ ] Format `0` maps to the same `Bundle` with `Missing()` listing the inputs format `1` adds (§5.1).
- [ ] Fixtures: clean, reader-role-only, rejected listener, truncated dump, identity changed, `v0.1.1`. Each with an expected JSON summary that any reader must produce.

### Task 4: xdsview v0.7.3
- [ ] Bump; `make test` and goldens unchanged; close kgwctl#19 with the commit.

## Sub-phase 4c.2 — Bundle additions and alert context

### Task 5: Namespaces, EndpointSlices, backend namespaces
**Files:** `internal/bundle/collect/workloads.go`, `collect/resources.go`, tests.
- [ ] Namespace name and labels for every listed namespace and the discovery scope's (§5.1).
- [ ] EndpointSlices and Services in workload namespaces plus every namespace a collected route's backendRefs name.
- [ ] Extracted-archive test: a route with a backend in another namespace brings that namespace's Services and EndpointSlices; redaction tests still pass.

### Task 6: Served kinds, CRD metadata, list outcomes
- [ ] `cluster/served.json`: group, version, resource, kind, namespaced, plus discovery failures.
- [ ] `cluster/crds.json`: Gateway API CRD names, served versions, bundle-version and channel annotations.
- [ ] List outcome per kind and namespace in the manifest, including empty lists.

### Task 7: Check-report producer and redaction field naming
- [ ] `check/check.json` adds `producer: {kgwctl, snellius}` (additive; the `Check` golden updates).
- [ ] A pattern-pass rewrite in a condition message, label value or Prometheus label value names its field in `redactions.json` (§5.5).

### Task 8: Alert flags
**Files:** `internal/app/bundle.go`, tests.
- [ ] `--alert-time` (RFC 3339), `--alert-code`, `--alert-install` (`ns/name`), `--alert-cluster`; each ≤256 printable bytes, pattern-redacted; invalid input → exit 2 before collection.
- [ ] Manifest `alert` absent without flags; present with each set field.

## Sub-phase 4c.3 — `bundle analyze`

### Task 9: View and header
**Files:** `internal/bundleview/view.go`, `header.go`, tests.
- [ ] R4, R5 (5-minute note), Review Focus 5.

### Task 10: Coverage
- [ ] R6, R7, list outcomes, `Missing()` for format `0` (Review Focus 1, 3, 4).

### Task 11: Recorded report and proxies
- [ ] R8, R9: the saved `Check` as written, with producer.
- [ ] §6.4 rule; R10, R11 through `internal/proxyview` with `model.CaptureComplete` for usable dumps (Review Focus 2).

### Task 12: Command, text, JSON, exit codes
**Files:** `internal/app/bundle_analyze.go`, `internal/print`, goldens, `docs/output.md`, README.
- [ ] `bundle analyze <archive>|-`, `-o`, `--max-size`; no kubeconfig loaded (test with an unreadable `KUBECONFIG`).
- [ ] `BundleAnalysis` envelope; text sections per §6.2; exit codes R14.
- [ ] Goldens on the conformance fixtures.
- [ ] `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`.

## Sub-phase 4c.4 — Offline recompute (waits on O2)

Planned when the Snellius offline API is designed. Content: §7 requirements, R12, the `recomputed` and `differences` fields, a parity test on the conformance fixtures.
