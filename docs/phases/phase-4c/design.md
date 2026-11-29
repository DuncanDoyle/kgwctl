# Phase 4c — Bundle analysis: Design

r2, 2026-11-29. Author: Claude (Opus 5.5). Status: draft, waiting for the owner. r2 takes the Codex design review ([`reviews/design-codex.md`](reviews/design-codex.md), all 12 findings accepted) and three corrections from the Snellius session.

Sources: roadmap Phase 4c, D-037, program edge E16 and Component roles (kgateway-tooling `6bc00f9`), snellius#74 with the owner's inputs of 2026-11-29, the research in `.agents-tmp/4c-research.md` (kgwctl `7e0ef6f`, Snellius `v0.9.0`, xdsview `v0.7.2`), a Codex consult on placement (`.agents-tmp/4c-reader-codex.md`) and the Snellius session's view (2026-11-29). Items marked *(our call)* are the author's choices; the owner confirms them with the design.

## 1. Goal and scope

Analyze a kgwctl support bundle without access to the cluster. Two consumers read the same bundle: `kgwctl bundle analyze` in a terminal, and Snellius bundle mode in the UI (snellius#74). For the same bundle and the same library versions they give the same findings.

The typical flow (owner, 2026-11-29):
1. A findings metric fires an alert in production (`snellius-agent`, Snellius Phase 11).
2. The operator runs `kgwctl bundle` there, with the alert context.
3. Outside production, someone runs `kgwctl bundle analyze` or opens the bundle in Snellius.

In scope:
- A shared bundle format module and a safe archive reader (§4).
- Bundle additions that the checks need (§5).
- Alert context on `kgwctl bundle` (§5.4).
- `kgwctl bundle analyze <archive>` (§6).
- Recomputing findings offline with the Snellius engine, once Snellius ships its offline API (§7, sub-phase 4c.4).
- xdsview `v0.7.3` (kgwctl#19).

### Anti-goals
- No daemon, exporter or schedule in kgwctl. Continuous signals are `snellius-agent`'s (program Component roles).
- Never report "clean" for data the bundle doesn't hold. Absent, denied, skipped, failed, truncated, excluded and out-of-scope data stay visible as such.
- Never mature a hold by advancing the clock. One snapshot can't prove a finding that needs time.
- No finding logic in kgwctl. Findings come from the Snellius engine; kgwctl renders them.
- No AI agent in kgwctl. The JSON is the agent's input; bundle text is untrusted input for any agent.
- No upload, hosting or authorization model in kgwctl. Bundle mode's authorization is Snellius's.
- No change to the capture boundary: `-n` still bounds every collector (Phase 4 design §8.1), and scope exclusions stay counts.

## 2. Where each piece lives (DD-1)

kgwctl imports Snellius, so Snellius can't import the kgwctl module without a loop. The owner wants the UI to read bundles, so the reader can't be kgwctl-only.

| Piece | Home | Reason |
|---|---|---|
| (a) Wire format types: manifest, item, statuses, paths, format version | a new small module, owned by kgwctl (§4) | one wire contract for the writer and both readers |
| (b) Safe archive reader | the same module | one set of archive rules; a security fix lands once |
| (c) Bundle → `cache.Snapshot`, `collect.Snapshot`, `engine.Config` without discovery | Snellius `pkg/` | Snellius knows its engine inputs |
| (d) Offline semantics: fixed capture time, holds "corroborated, not established", coverage → unknown | Snellius engine and health code | each rule owns what one snapshot can prove |
| (e) xdsview per replica | xdsview for the analysis; the replica evidence rule (§6.4) written in the format module's docs | same evidence rule in both consumers |
| (f) Rendering | kgwctl: text and versioned JSON. Snellius: the UI | presentation, no finding logic |

Rejected:
- **Format types in Snellius `pkg/`.** kgwctl owns the format (program Component roles); a writer change would wait on a Snellius tag.
- **A nested module in the kgwctl repo.** Its import path changes when kgwctl moves into kgateway-dev/kgateway (Phase 7), and Snellius would then import from the kgateway repo.
- **Two decoders from a written spec.** Two archive readers drift, and each needs its own security fixes.

The new module needs its own repo, which is a new program component (open item O1). Working name: `github.com/DuncanDoyle/kgwbundle` *(our call)*. It depends on the standard library and a YAML package only, and is Apache-2.0 like the other components.

**Wire types, not collector types (DD-2).** kgwctl's `pkg/bundle` types (`Source`, `Replica`, …) use Kubernetes types (`types.UID`, `corev1.PodPhase`) and `Op` with its own text encoding. Aliasing them to a dependency-light module would either pull in Kubernetes or break downstream collector code. So `pkg/bundle` keeps its public types, `ValidatePath` and `ErrInvalidPath` unchanged (D-009). The format module defines its own wire types with plain fields (`UID string`, `Phase string`, `Operation string`) whose JSON matches today's bytes. kgwctl converts at the manifest-writing boundary. A downstream fixture that uses the typed fields, `ValidatePath` and `errors.Is(err, ErrInvalidPath)` must keep compiling.

Agreed with the Snellius session (2026-11-29): (c) and (d) land in Snellius's bundle-mode phase, right after its Phase 9, as its first sub-phase. Snellius estimates `v0.11.0` if Phase 9 ships as `v0.10.0` (O2). Snellius designs that API; §7 lists kgwctl's requirements only.

## 3. Behaviour

### 3.1 Commands and flags

`kgwctl bundle` (existing) gets alert-context flags *(our call on names)*:

| Flag | Value | Stored as |
|---|---|---|
| `--alert-time` | RFC 3339 time | `alert.time` |
| `--alert-code` | finding code, e.g. `KGWUI-023` | `alert.code` |
| `--alert-install` | `<namespace>/<deployment>` of the controller | `alert.install` |
| `--alert-cluster` | free text, the cluster's name in the user's monitoring | `alert.cluster` |

Each value is at most 256 bytes of printable text and goes through the redaction pattern pass. Without any `--alert-*` flag, the manifest has no `alert` field.

New: `kgwctl bundle analyze <archive>`:
- `<archive>` is a path or `-` for stdin.
- `-o text|json|yaml`, default text.
- `--max-size`: cap on the uncompressed archive, default `1Gi` *(our call)*; members keep their per-kind caps (§4.3).
- It makes no Kubernetes API request and needs no kubeconfig.

### 3.2 Requirements (input → output)

| # | Input | Output |
|---|---|---|
| R1 | A bundle from kgwctl `v0.1.x` (no format version) | Read as format `0` through a written legacy mapping. The report lists the inputs that format lacks. |
| R2 | A bundle with a newer major format version than the reader knows | Exit 2, stdout empty, stderr: "bundle format N is newer than this kgwctl supports". |
| R3 | A malformed or hostile archive: a link, `..`, a second root, a duplicate name, a member over its cap, a total over `--max-size`, a gzip bomb, trailing data or a second gzip stream, YAML with deep nesting or aliases | Exit 2, stdout empty, the reason on stderr. No file is written to disk. |
| R4 | A readable bundle | A header: format version, the kgwctl build that wrote it, capture start and end, scope (namespaces, installs, `--all-controllers`, `-n`, `--no-endpoints`), and the alert context with the gap between alert time and capture start. |
| R5 | Alert time and capture start | The gap is shown with its sign, e.g. "captured 14m after the alert". From +5 minutes on *(our call)*, the text adds that the capture may not explain the alert. A negative gap gets no such note and is shown as "before the alert". |
| R6 | Items and collectors with a status other than `ok` | Coverage lists each with path, status and reason, plus collector-level failures and timeouts. Scope exclusions show as counts per kind and reason. A truncated or interrupted manifest is shown with its omitted counts. |
| R7 | An item that is `ok` but truncated, inconsistent with its member (§4.2), or whose source identity is not `verified` | Listed in coverage. Its content is not used as evidence. |
| R8 | `check/check.json` present and usable | Its findings are shown as "recorded at capture", with the check time, its own `incomplete` flag and the producing kgwctl and Snellius versions when the bundle has them. |
| R9 | `check/check.json` absent or not usable | Coverage says so. No recorded findings are invented. |
| R10 | A proxy replica with a usable config dump (§6.4) | Per replica: listener states (active, warming, draining, rejected with Envoy's error details), xdsview warnings, and `rds-missing` only under §6.4's key rule. Convergence with the controller is shown as `unknown` (E14). |
| R11 | A replica whose dump is not usable | The replica is listed with the reason. No `rds-missing` claim is made. |
| R12 | 4c.4: Snellius offline API available | Findings "recomputed offline" are shown next to the recorded ones. Hold-based codes read "corroborated, not established". Inputs the bundle lacks give "could not check". Differences are classified (§7). |
| R13 | `-o json` or `-o yaml` | One envelope, `kind: BundleAnalysis`, in `kgwctl.kgateway.dev/v1alpha2` (additive kind, §6.3). The coverage verdict is always present, whatever the exit code. |
| R14 | Exit codes | See §3.3. |

### 3.3 Exit codes (DD-3)

"Evaluated evidence" is what this version of the command analyses: the manifest, the recorded check report, the proxy dumps, and from 4c.4 the offline recompute. Checks the command doesn't evaluate (before 4c.4: all offline checks) are reported as "not evaluated by this version" and don't affect the exit code.

Precedence, first match wins *(our call, same order as `check`, `internal/app/check.go:302`)*:

| # | Condition | Exit |
|---|---|---|
| 1 | The archive can't be read (R2, R3) | 2 |
| 2 | At least one finding of severity warning or error: recorded, recomputed, or from a proxy (rejected listener, `rds-missing`). Info findings don't count, as in `check` (`internal/view/check.go:200`). 4c.4: "corroborated, not established" counts as a finding. | 1 |
| 3 | A gap in the evaluated evidence: recorded report missing, unusable or `incomplete`; a proxy dump unusable; a collector failed or timed out; a truncated manifest; 4c.4: a check that reads "could not check" | 2 |
| 4 | Otherwise | 0 |

Exit 0 therefore certifies: no warning or error in the evaluated evidence, and no gap in it. It never certifies checks that this version doesn't evaluate. The coverage verdict is in the JSON for every exit code.

### 3.4 What changes for users

- `kgwctl bundle` writes a format version, more inputs (§5) and optional alert context. Existing paths keep their meaning; readers that ignore new files keep working.
- `check/check.json` gains the producing versions (additive fields).
- A new command, `bundle analyze`.
- RBAC: no new rules. The reader role already grants `namespaces`, `endpointslices` and `customresourcedefinitions` (`docs/rbac.yaml:39-52`).

## 4. Format module (`kgwbundle`, working name)

### 4.1 Content
- Wire types for the manifest, item, source, replica, container, statuses, scope, install, discovery scope, window and exclusions, with JSON identical to today's (DD-2).
- A format version: `formatVersion` in the manifest, starting at `1`, separate from the envelope's `schemaVersion`. Minor additions keep the major version; a reader ignores unknown fields. The reader limits in §4.3 are part of the format version: a change to them is a format change.
- The legacy mapping for format `0` (kgwctl `v0.1.x`).
- The replica evidence rule (§6.4), as documentation and as a function both consumers call.
- Conformance fixtures: small bundles that both readers must decode the same way, including hostile ones (R3).

kgwctl keeps the collectors, the `Sink` and `Collector` interfaces, `Env`, redaction and its public `pkg/bundle` types (DD-2).

### 4.2 Reconciliation of manifest and members
The writer can record several attempts for one path (an `ok` record and a `dropped` duplicate, `internal/bundle/staging.go:52`), cut manifest lists, or write a minimal or placeholder manifest. The reader keeps all of it:
- Per path it returns every record, and marks the committed one: the record whose status is `ok` and whose member exists with the recorded size.
- An `ok` record with a missing or size-mismatched member is `inconsistent` and never evidence.
- A member with no record is `unlisted`. Analysis doesn't use it as evidence. When the manifest was cut, coverage shows the omitted counts next to the unlisted members.
- A replica's evidence joins on namespace, Pod and UID, matched against the manifest's replica inventory; identity `verified` alone is not enough.
- Collector statuses and the manifest's `truncated` flag are exposed as coverage.

### 4.3 Reader limits
- Streams the tar.gz in memory; never extracts to disk. Reads the archive to the end: checks the gzip trailer and rejects trailing data and a second gzip stream.
- Rejects non-regular members (links, devices), paths outside the single root, `..`, case-insensitive duplicates and file/folder clashes.
- Classifies each member by path into a cap: the writer's payload caps (`internal/bundle/stage.go:40-44`: logs 10Mi, config dump 64Mi, metrics 8Mi, manifest 4Mi, other 16Mi) and its footer caps for `redactions.json`, `errors.txt` and `run.log`. Unknown members use the "other" cap and are ignored by analysis.
- Caps the total uncompressed bytes (caller-set) and the member count.
- Bounds decoding: JSON and YAML depth, YAML aliases, object count.
- The same limits apply to a path and to stdin.

## 5. Bundle additions (kgwctl writer)

### 5.1 Inputs for the checks
All additions stay inside the existing capture boundary: the run's namespace bound (`-n`) and the discovery scope (Phase 4 design §8.1). Evidence outside it is reported as "not collected (outside the run's bound)", never collected.

| Addition | For | Notes |
|---|---|---|
| Namespaces: name and labels only | KGWUI-004, 007, 009 (scope) | the namespaces the run collects from |
| EndpointSlices and Services | KGWUI-013, 023 | in workload namespaces plus the backend namespaces the existing workload selection already adds (`internal/app/bundle_scope.go:206`), within the `-n` bound |
| Served kinds: group, version, resource, kind, namespaced; discovery failures | KGWUI-008, 014 hints | records the API server's view, so an empty kind still leaves a trace |
| Gateway API CRDs: name, served versions, bundle-version and channel annotations | KGWUI-022 | metadata only, no schemas |
| Retained-evidence outcome per kind and namespace | coverage | `none found` only for a successful list with no exclusions and no dropped writes; `partial` with counts otherwise. Bounded like the other manifest lists, with omitted counts |

The event lookback start is already recorded (`Window.Since`); capture start is `Window.Start`.

### 5.2 Format version and manifest
`formatVersion: 1`, the build that wrote it, and the additions above. The minimal and placeholder manifests (`internal/bundle/manifest.go:299`, `footers.go:38`) keep `formatVersion`, so a bounded format-1 bundle never reads as format 0. The recorded flags keep `--no-endpoints`, which §6.4 reads.

### 5.3 Check report
`check/check.json` gains `producer: {kgwctl, snellius}` versions.

### 5.4 Alert context
`alert: {time, code, install, cluster}` in the manifest, from §3.1.

### 5.5 Redaction
`redactions.json` already lists rule, location and count per file, without values (D-026). Its locations aggregate array elements (`[]`) and map keys, and the footer can omit entries. No new locator format is added *(our call)*. Instead, a conservative rule: when a file has a pattern hit in a condition message, a label value or a Prometheus sample, or its footer entry was omitted, message-parsing checks (KGWUI-013, 015) treat that whole file as unreliable. What is redacted doesn't change.

## 6. `bundle analyze`

### 6.1 Flow
1. Read the archive with the format module (§4). Stop on R2 or R3.
2. Build the header (R4, R5) and coverage (R6, R7).
3. Show the recorded report (R8, R9).
4. Analyze each proxy replica with xdsview (§6.4).
5. 4c.4: run the Snellius offline API and compare (R12, §7).
6. Render text or the `BundleAnalysis` envelope; set the exit code (§3.3).

### 6.2 Text
Sections in order: Bundle (header and alert), Coverage, Findings recorded at capture, Proxies, Not evaluated, and in 4c.4 Findings recomputed offline plus Differences. Each section says when it is empty. Exact wording is left to the builder within these rules.

### 6.3 JSON
`kind: BundleAnalysis`, fields: `bundle` (format, producer, capture window, scope, alert, alertGap), `coverage` (verdict, items, collectors, exclusions, evidence outcomes, missing inputs for format 0), `recorded` (the saved `Check` item as written, plus its producer), `proxies` (per replica: identity, usable, reason, listeners, warnings, convergence `unknown`), `notEvaluated`, `recomputed` and `differences` (4c.4; absent before). Recorded and recomputed findings are never merged into one list.

### 6.4 Replica evidence rule
A config dump is usable when it is the committed `ok` record for its path, its member is consistent, it is not truncated, and its source matches a replica in the inventory by namespace, Pod and UID with identity `verified`.

A usable dump is parsed as complete (`model.CaptureComplete`), because the bundle fetched the full `/config_dump`, with two limits:
- **Endpoints.** A bundle taken with `--no-endpoints` has no EDS section. Its dumps are complete except EDS; warnings that depend on endpoints read as unknown.
- **Join keys.** Redaction rewrites strings but removes no resource. Rewritten values are placeholders: nothing compares or hashes them. A pattern pass can make two different route config names identical, which would hide a missing route config. So `rds-missing` is claimed, and a route config counts as found, only when `redactions.json` shows no pattern hit on route config names or `route_config_name` fields in that dump. Otherwise the RDS join reads `unknown`. This also covers format-0 dumps; a missing footer entry means `unknown`.

Convergence with the controller is never decided from a bundle (E14); each replica shows it as `unknown`.

## 7. Offline recompute (4c.4, after the Snellius release)

Snellius designs the offline API in its bundle-mode phase; these are kgwctl's requirements for it. The owner approves both designs.
- **Input:** the format module's reader result, including the discovery scope and exclusion counts, so out-of-scope objects read as excluded, not absent. No kubeconfig, no discovery client. The snapshot builder also takes plain objects and facts, not only an archive, so Phase 5 can overlay manifests on a live baseline without building an archive.
- **Time:** `Now` is the capture end in the manifest *(our call)*; fresh engine state; one `Compute`; the clock never advances. Items keep their own `capturedAt`, and joins across items respect it.
- **Holds:** hold-based codes return "corroborated, not established" with the evidence that would establish them (for KGWUI-023: the Service, port and endpoint counts, not only a pending count, `snellius pkg/health/endpoints.go:145`).
- **History:** branches that need history (event deltas, reject growth, counter growth) return "could not check". Instant branches of mixed checks still decide (KGWUI-024: the withheld signal decides, the release branch can't, `pkg/health/withheld.go:138`).
- **Coverage:** inputs the bundle lacks map to unknown access, never to empty. Excluded routes leave KGWUI-004 undecided offline unless the bundle was taken with `--all-controllers`.
- **Versions:** the result carries the Snellius version.
- **Differences** between recorded and recomputed are classified: `changed` (both decided, different result), `undecided offline` (recorded, but the offline run lacks evidence or hits a hold), `new offline` (recomputed only, e.g. a newer rule).

## 8. Testing

- **Format module:** conformance fixtures, hostile archives (R3, including trailing data and a second gzip stream), legacy format `0` (a real `v0.1.1` bundle from the kind cluster), round trip writer → reader on a path and on stdin, reconciliation cases (§4.2: duplicate records, `ok` without member, unlisted member, cut manifest).
- **kgwctl compatibility:** a downstream collector fixture that uses `pkg/bundle`'s typed fields, `ValidatePath` and `errors.Is(err, ErrInvalidPath)` compiles unchanged (DD-2). Existing `manifest.json` bytes change only by `formatVersion`.
- **kgwctl writer:** the additions in §5 in the extracted-archive tests; `-n` still bounds them (a backend in another namespace is not collected under `-n` and is reported); minimal and placeholder manifests keep `formatVersion`; alert flag validation.
- **`bundle analyze`:** goldens for text, JSON and YAML on writer-produced fixtures: clean; reader role only; a rejected listener; a usable dump that gives `rds-missing`; a dump whose route config names were redacted (RDS `unknown`); a `--no-endpoints` bundle; a dropped oversize config dump; a truncated `ok` text item; identity changed; a cut manifest; `v0.1.1`. Exit codes per §3.3, including R2 and R3 with empty stdout, and both sides of the 5-minute alert threshold.
- **Live:** `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`: capture with alert flags, analyze offline, check the header and the proxies section.
- **4c.4:** fixtures with independent expectations for KGWUI-023 (corroborated, not established), KGWUI-024 (withheld decides, release undecided) and KGWUI-004 (recorded, undecided offline because the route was excluded); parity with Snellius on the shared fixtures.

## 9. Dependencies

- New module `kgwbundle` (O1): tagged before kgwctl pins it, and registered under E16 before a kgwctl release uses it.
- xdsview `v0.7.3` (kgwctl#19).
- 4c.4 waits on the Snellius release with the offline API (O2).

## 10. Risks

| Risk | Mitigation |
|---|---|
| A partial bundle reads as clean | §3.3 exit precedence; coverage per item, collector and kind; "not evaluated" listed |
| A hostile archive | §4.3 limits and path rules; fixtures |
| Recorded and recomputed findings disagree and confuse users | separate lists, classified differences, both producer versions |
| The format contract drifts between writer and readers | one module, a format version that includes the limits, conformance fixtures |
| Pod name reuse joins the wrong evidence | join on namespace, Pod and UID (§4.2) |
| Redaction hides a missing route config | §6.4 key rule |
| Owner declines a new repo | fall back to Snellius `pkg/` for the format, with kgwctl approving format changes (O1) |

## 11. Proposed sub-phases

| Sub-phase | Content | Waits on |
|---|---|---|
| 4c.1 | the format module: wire types, format version, legacy mapping, reconciliation, safe reader, evidence rule, fixtures; tag it; kgwctl writer converts to it; register under E16; xdsview `v0.7.3` | O1 |
| 4c.2 | bundle additions (§5), alert context, check-report producer | 4c.1 |
| 4c.3 | `bundle analyze`: header, coverage, recorded report, proxies; text, JSON, YAML, exit codes. Release milestone *(our call: `v0.2.0`)* | 4c.2 |
| 4c.4 | offline recompute and differences | Snellius offline API (O2) |

Phase 4c closes after 4c.4, not at the 4c.3 release: D-037, E16 and Phase 5 need the snapshot built from a bundle. If the owner moves 4c.4 to a later phase (O3), a `decisions.md` entry records it and names what Phase 5 then waits on.

## 12. Left to the builder
Exact text wording, the internal package layout in kgwctl, and golden file names.

## 13. Open items (owner)
- **O1.** Create the repo `DuncanDoyle/kgwbundle` (name open) as a new program component, owned by kgwctl? Needs a program decision.
- **O2.** Should Snellius ship (c)+(d) as a library-only minor before bundle mode's UI, so kgwctl 4c.4 can follow sooner?
- **O3.** Release `v0.2.0` at 4c.3 and keep Phase 4c open until 4c.4? (Default in this design.)
- **O4.** Confirm the *(our call)* items: flag names, the 5-minute alert-gap note, `--max-size 1Gi`, the exit precedence (§3.3), `Now` = capture end, and the conservative redaction rule (§5.5).
