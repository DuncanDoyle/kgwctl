# Phase 4c — Bundle analysis: Design

r1, 2026-11-29. Author: Claude (Opus 5.5). Status: draft, waiting for the Codex design review and the owner.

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
- Never report "clean" for data the bundle doesn't hold. Absent, denied, skipped, failed, truncated and out-of-scope data stay visible as such.
- Never mature a hold by advancing the clock. One snapshot can't prove a finding that needs time.
- No finding logic in kgwctl. Findings come from the Snellius engine; kgwctl renders them.
- No AI agent in kgwctl. The JSON is the agent's input; bundle text is untrusted input for any agent.
- No upload, hosting or authorization model in kgwctl. Bundle mode's authorization is Snellius's.

## 2. Where each piece lives (DD-1)

kgwctl imports Snellius, so Snellius can't import the kgwctl module without a loop. The owner wants the UI to read bundles, so the reader can't be kgwctl-only.

| Piece | Home | Reason |
|---|---|---|
| (a) Format types: manifest, item, statuses, paths, format version | a new small module, owned by kgwctl (§4) | one wire contract for the writer and both readers |
| (b) Safe archive reader | the same module | one set of archive rules; a security fix lands once |
| (c) Bundle → `cache.Snapshot`, `collect.Snapshot`, `engine.Config` without discovery | Snellius `pkg/` | Snellius knows its engine inputs |
| (d) Offline semantics: fixed capture time, holds "corroborated, not established", coverage → unknown | Snellius engine and health code | each rule owns what one snapshot can prove |
| (e) xdsview per replica | xdsview for the analysis; the replica selection and completeness rule in §6.4 | same evidence rule in both consumers |
| (f) Rendering | kgwctl: text and versioned JSON. Snellius: the UI | presentation, no finding logic |

Rejected:
- **Format types in Snellius `pkg/`.** kgwctl owns the format (program Component roles); a writer change would wait on a Snellius tag.
- **A nested module in the kgwctl repo.** Its import path changes when kgwctl moves into kgateway-dev/kgateway (Phase 7), and Snellius would then import from the kgateway repo.
- **Two decoders from a written spec.** Two archive readers drift, and each needs its own security fixes.

The new module needs its own repo, which is a new program component (open item O1). Working name: `github.com/DuncanDoyle/kgwbundle` *(our call)*. It depends on the standard library and a YAML package only, and is Apache-2.0 like the other components.

Agreed with the Snellius session (2026-11-29): (c) and (d) land in Snellius's bundle-mode phase, right after its Phase 9, as its first sub-phase. Snellius estimates `v0.11.0` if Phase 9 ships as `v0.10.0` (O2).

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
- `--max-size`: cap on the uncompressed archive, default `1Gi` *(our call)*; members keep their per-kind caps (§4.2).
- It makes no Kubernetes API request and needs no kubeconfig.

### 3.2 Requirements (input → output)

| # | Input | Output |
|---|---|---|
| R1 | A bundle from kgwctl `v0.1.x` (no format version) | Read as format `0` through a written legacy mapping. The report says which inputs that format lacks. |
| R2 | A bundle with a newer major format version than the reader knows | Exit 2: "bundle format N is newer than this kgwctl supports". Nothing else is printed as analysis. |
| R3 | A malformed or hostile archive: a link, `..`, a second root, a duplicate name, a member over its cap, a total over `--max-size`, a gzip bomb, YAML with deep nesting or aliases | Exit 2 with the reason. No file is written to disk. |
| R4 | A readable bundle | A header: format version, the kgwctl build that wrote it, capture start and end, scope (namespaces, installs, `--all-controllers`), and the alert context with the gap between alert time and capture start. |
| R5 | The alert time is before capture start | The gap is shown, e.g. "captured 14m after the alert". From 5 minutes on *(our call)*, the text adds that the capture may not explain the alert. |
| R6 | Items with status `denied`, `skipped`, `disabled`, `failed`, `timeout`, `dropped` | A coverage section lists each with path, status and reason. Scope exclusions show as counts per kind and reason. |
| R7 | An item that is `ok` but truncated, or whose source identity is `changed` or `gone` | Listed in coverage as truncated or as describing a different Pod. Its content is not used as evidence for a replica. |
| R8 | `check/check.json` present | Its findings are shown as "recorded at capture", with the check time and the producing kgwctl and Snellius versions when the bundle has them. |
| R9 | `check/check.json` absent or not `ok` | Coverage says so. No recorded findings are invented. |
| R10 | A proxy replica with a usable config dump (§6.4) | Per replica: listener states (active, warming, draining, rejected with Envoy's error details), xdsview warnings, and `rds-missing` when the dump is complete. |
| R11 | A replica whose dump is not usable | The replica is listed with the reason. No `rds-missing` claim is made. |
| R12 | 4c.4: Snellius offline API available | Findings "recomputed offline" are shown next to the recorded ones. Hold-based codes read "corroborated, not established". Inputs the bundle lacks give "could not check", never a clean result. Differences between recorded and recomputed are listed. |
| R13 | `-o json` | One envelope, `kind: BundleAnalysis`, in `kgwctl.kgateway.dev/v1alpha2` (additive kind, §6.3). |
| R14 | Exit codes | 0: no findings and full coverage. 1: at least one finding (recorded, recomputed, or a rejected listener). 2: the archive can't be read, or there are no findings but coverage has gaps that leave a check undecided. Same meaning as `check` *(our call)*. |

### 3.3 What changes for users

- `kgwctl bundle` writes a format version, more inputs (§5) and optional alert context. Existing paths keep their meaning; readers that ignore new files keep working.
- `check/check.json` gains the producing versions (additive fields).
- A new command, `bundle analyze`.
- RBAC: no new rules. The reader role already grants `namespaces`, `endpointslices` and `customresourcedefinitions` (`docs/rbac.yaml:40-52`).

## 4. Format module (`kgwbundle`, working name)

### 4.1 Content
- The manifest and item types, moved from kgwctl `internal/bundle` (`manifest.go:64-97`), plus the public types now in kgwctl `pkg/bundle` that describe the archive: `Source`, `CaptureIdentity`, `ItemStatus`, `CollectorStatus`, `Scope`, `Install`, `DiscoveryScope`, `Window`, `Replica`, `Container`, `ExcludeReason`, the path constants and `ValidatePath`.
- A format version: `formatVersion` in the manifest, starting at `1`. It is separate from the envelope's `schemaVersion`. Minor additions keep the major version; a reader ignores unknown fields and files.
- The legacy mapping for format `0` (kgwctl `v0.1.x`).
- Conformance fixtures: small bundles that both readers must decode the same way, including hostile ones (R3).

kgwctl keeps the collectors, the `Sink` and `Collector` interfaces, `Env` and redaction. `pkg/bundle` re-exports or aliases the moved types, so downstream collector code keeps compiling (D-009).

### 4.2 Reader
- Streams the tar.gz in memory; never extracts to disk.
- Rejects non-regular members (links, devices), paths outside the single root, `..`, case-insensitive duplicates and file/folder clashes.
- Caps: total uncompressed bytes (caller-set), member count, and per-member caps matching the writer's (`internal/bundle/stage.go:40-44`: logs 10Mi, config dump 64Mi, metrics 8Mi, manifest 4Mi, other 16Mi).
- Bounds decoding: JSON and YAML depth, YAML aliases, object count.
- Returns the manifest, a lookup by path, and per item the status, truncation and identity, so a consumer can't use an item without seeing its status.

## 5. Bundle additions (kgwctl writer)

### 5.1 Inputs for the checks
| Addition | For | Notes |
|---|---|---|
| Namespaces: name and labels only | KGWUI-004, 007, 009 (scope) | every namespace the bundle lists objects in, plus the discovery scope's |
| EndpointSlices and Services | KGWUI-013, 023 | in workload namespaces and in every namespace a collected route's backendRefs point to |
| Served kinds: group, version, resource, kind, namespaced; discovery failures | KGWUI-008, 014 hints | records the API server's view, so an empty kind still leaves a trace |
| Gateway API CRDs: name, served versions, bundle-version and channel annotations | KGWUI-022 | metadata only, no schemas |
| List outcome per kind and namespace, including empty lists | coverage | tells "none found" from "not collected" |
| Event window start | KGWUI-020 | already in `Window`; the reader exposes it |

### 5.2 Format version and manifest
`formatVersion: 1`, the build that wrote it, and the additions above. The manifest stays one `BundleManifest` envelope.

### 5.3 Check report
`check/check.json` gains `producer: {kgwctl, snellius}` versions.

### 5.4 Alert context
`alert: {time, code, install, cluster}` in the manifest, from §3.1. Capture start and end are already recorded.

### 5.5 Redaction
`redactions.json` already lists rule, location and count per file. 4c makes sure a rewrite of a condition message, a label value or a Prometheus label value names its field, so a consumer can mark a message-parsing check (KGWUI-013, 015) as unreliable for that object. No change to what is redacted.

## 6. `bundle analyze`

### 6.1 Flow
1. Read the archive with the format module (§4.2). Stop on R2 or R3.
2. Build the header (R4, R5) and coverage (R6, R7).
3. Show the recorded report (R8, R9).
4. Analyze each proxy replica with xdsview (§6.4).
5. 4c.4: run the Snellius offline API and compare (R12).
6. Render text or the `BundleAnalysis` envelope; set the exit code (R14).

### 6.2 Text
Sections in order: Bundle (header and alert), Coverage, Findings recorded at capture, Proxies, and in 4c.4 Findings recomputed offline plus Differences. Each section says when it is empty. Exact wording is left to the builder within these rules.

### 6.3 JSON
`kind: BundleAnalysis`, fields: `bundle` (format, producer, capture window, scope, alert, alertGap), `coverage` (items, exclusions, list outcomes), `recorded` (the saved `Check` item as written, plus its producer), `proxies` (per replica: identity, usable, reason, listeners, warnings), `recomputed` and `differences` (4c.4; absent before). Recorded and recomputed findings are never merged into one list.

### 6.4 Replica evidence rule
A config dump is usable when its item is `ok`, not truncated and its identity is `verified`. A usable dump is parsed as complete (`model.CaptureComplete`), because the bundle fetched the full `/config_dump`. Redaction rewrites strings inside the dump but removes no resource, so completeness holds. An unusable dump is listed, not parsed. The rule is written into the format module's docs so Snellius applies the same one.

## 7. Offline recompute (4c.4, after the Snellius release)

kgwctl consumes the Snellius offline API; Snellius designs it. kgwctl's requirements for it:
- Input: the format module's reader result. No kubeconfig, no discovery client.
- `Now` fixed at capture time; fresh engine state; one `Compute`; the clock never advances.
- Hold-based codes return "corroborated, not established" with their evidence. History-dependent branches (event deltas, reject growth, counter growth) return "could not check". Instant branches of mixed checks still decide.
- Inputs the bundle lacks map to unknown access, never to empty.
- The result carries the Snellius version, so recorded and recomputed findings can be compared.

## 8. Testing

- Format module: conformance fixtures, hostile archives (R3), legacy format `0` (a real `v0.1.1` bundle from the kind cluster), round trip writer → reader.
- kgwctl writer: the additions in §5 in the extracted-archive tests, redaction tests unchanged plus the field naming in §5.5, alert flag validation.
- `bundle analyze`: goldens for text and JSON on recorded bundles: a clean one, one with denied logs and port-forward, one with a rejected listener, one truncated, one from `v0.1.1`. Exit codes per R14.
- Live: `hack/live-check.sh` gets a `bundle-analyze` step on kind `kgwctl-live`: capture with alert flags, analyze offline, check the header and the proxies section.
- 4c.4: parity test with Snellius on the shared fixtures.

## 9. Dependencies

- New module `kgwbundle` (O1). kgwctl imports it; Snellius will.
- xdsview `v0.7.3` (kgwctl#19).
- 4c.4 waits on the Snellius release with the offline API (O2).

## 10. Risks

| Risk | Mitigation |
|---|---|
| A partial bundle reads as clean | coverage per item and per list; exit 2 when a gap leaves a check undecided (R14) |
| A hostile archive | §4.2 caps and path rules; fixtures |
| Recorded and recomputed findings disagree and confuse users | shown separately, with differences listed and both producer versions |
| The format contract drifts between writer and readers | one module, a format version, conformance fixtures |
| Pod name reuse joins the wrong evidence | identity and UID per item (R7) |
| Owner declines a new repo | fall back to Snellius `pkg/` for the format, with kgwctl approving format changes (O1) |

## 11. Proposed sub-phases

| Sub-phase | Content | Waits on |
|---|---|---|
| 4c.1 | the format module: types, format version, legacy mapping, safe reader, fixtures; kgwctl writer moves onto it; xdsview `v0.7.3` | O1 |
| 4c.2 | bundle additions (§5), alert context, check-report producer | 4c.1 |
| 4c.3 | `bundle analyze`: header, coverage, recorded report, proxies; text, JSON, exit codes; release *(our call: `v0.2.0`)* | 4c.2 |
| 4c.4 | offline recompute and differences | Snellius offline API (O2) |

The phase can close after 4c.3, with 4c.4 tracked as its own sub-phase or moved to a later phase (O3).

## 12. Left to the builder
Exact text wording, the internal package layout in kgwctl, and golden file names.

## 13. Open items (owner)
- **O1.** Create the repo `DuncanDoyle/kgwbundle` (name open) as a new program component, owned by kgwctl? Needs a program decision.
- **O2.** Should Snellius ship (c)+(d) as a library-only minor before bundle mode's UI, so kgwctl 4c.4 can follow sooner?
- **O3.** Close Phase 4c after 4c.3 (release `v0.2.0`), with 4c.4 in a later release?
- **O4.** Confirm the *(our call)* items: flag names, the 5-minute alert-gap note, `--max-size 1Gi`, exit codes R14.
