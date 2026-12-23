# Phase 4c — Bundle analysis: Design

r5, 2026-11-29. Author: Claude (Opus 5.5). Status: approved by the owner 2026-11-30 ("approve and go"), including the changes after r5 listed below.
- r2 took the round-1 Codex review ([`reviews/design-codex.md`](reviews/design-codex.md)) and three corrections from the Snellius session.
- r3 took the round-2 review ([`reviews/design-codex-r2.md`](reviews/design-codex-r2.md)): a bundle no longer decides Envoy route joins (`rds-missing`, routes attached to listeners), because redaction can change the names the join uses (§6.4).
- r4 takes the round-3 review ([`reviews/design-codex-r3.md`](reviews/design-codex-r3.md)) by simplifying: a deliberately conservative gap rule (§3.3), one payload cap (§4.4), listener evidence read from today's xdsview parser with a pinned guarantee that the join never feeds it (§6.4, confirmed by the xdsview session), and kind outcomes and observation times moved to 4c.4, where Snellius's offline API defines what it needs (§7).
- r5 takes the round-4 review ([`reviews/design-codex-r4.md`](reviews/design-codex-r4.md)): listener evidence through a requested xdsview listener-only mode with per-entry decode (DD-4, O5), the member limit from the first format-1 writer, `--no-endpoints` not a gap in 4c.3, and the JSON-type guarantee scoped to listener fields.
- 2026-11-29 (after r5): alert context dropped for simplicity (D-038); R5 and plan Task 8 keep their numbers as removed.
- 2026-12-10: §15 (r8, the 4c.4 amendment, after Codex round 7) is **approved by the owner 2026-12-14 (D-043)**. Where it narrows R12, §3.3, §6.1–6.3, §7 and §8 for 4c.4, those places point to it.

Sources: roadmap Phase 4c, D-037, program edge E16 and Component roles (kgateway-tooling `6bc00f9`), snellius#74 with the owner's inputs of 2026-11-29, the research in `.agents-tmp/4c-research.md` (kgwctl `7e0ef6f`, Snellius `v0.9.0`, xdsview `v0.7.2`), a Codex consult on placement (`.agents-tmp/4c-reader-codex.md`) and the Snellius session's view (2026-11-29). Items marked *(our call)* are the author's choices; the owner confirms them with the design.

## 1. Goal and scope

Analyze a kgwctl support bundle without access to the cluster. Two consumers read the same bundle: `kgwctl bundle analyze` in a terminal, and Snellius bundle mode in the UI (snellius#74). For the same bundle and the same library versions they give the same findings.

The typical flow (owner, 2026-11-29):
1. A findings metric fires an alert in production (`snellius-agent`, Snellius Phase 11).
2. The operator runs `kgwctl bundle` there.
3. Outside production, someone runs `kgwctl bundle analyze` or opens the bundle in Snellius.

In scope:
- A shared bundle format module and a safe archive reader (§4).
- Bundle additions that the checks need (§5).
- `kgwctl bundle analyze <archive>` (§6).
- Recomputing findings offline with the Snellius engine, once Snellius ships its offline API (§7, sub-phase 4c.4).
- xdsview `v0.7.3` (kgwctl#19).

### Anti-goals
- No daemon, exporter or schedule in kgwctl. Continuous signals are `snellius-agent`'s (program Component roles).
- Never report "clean" for evaluated evidence the bundle doesn't hold (§3.3).
- Never mature a hold by advancing the clock. One snapshot can't prove a finding that needs time.
- No finding logic in kgwctl. Findings come from the Snellius engine; kgwctl renders them.
- No AI agent in kgwctl. The JSON is the agent's input; bundle text is untrusted input for any agent.
- No upload, hosting or authorization model in kgwctl. Bundle mode's authorization is Snellius's.
- No change to the capture boundary: `-n` still bounds every collector (Phase 4 design §8.1), and scope exclusions stay counts.
- No decision from a bundle that depends on a redacted value matching another value (§6.4).

## 2. Where each piece lives (DD-1)

kgwctl imports Snellius, so Snellius can't import the kgwctl module without a loop. The owner wants the UI to read bundles, so the reader can't be kgwctl-only.

| Piece | Home | Reason |
|---|---|---|
| (a) Wire format types: manifest, item, statuses, paths, format version | a new small module, owned by kgwctl (§4) | one wire contract for the writer and both readers |
| (b) Safe archive reader | the same module | one set of archive rules; a security fix lands once |
| (c) Bundle → `cache.Snapshot`, `collect.Snapshot`, `engine.Config` without discovery | Snellius `pkg/` | Snellius knows its engine inputs |
| (d) Offline semantics: fixed capture time, holds "corroborated, not established", coverage → unknown | Snellius engine and health code | each rule owns what one snapshot can prove |
| (e) xdsview per replica | xdsview for the analysis; the replica evidence rule (§6.4) in the format module | same evidence rule in both consumers |
| (f) Rendering | kgwctl: text and versioned JSON. Snellius: the UI | presentation, no finding logic |

Rejected:
- **Format types in Snellius `pkg/`.** kgwctl owns the format (program Component roles); a writer change would wait on a Snellius tag.
- **A nested module in the kgwctl repo.** Its import path changes when kgwctl moves into kgateway-dev/kgateway (Phase 7), and Snellius would then import from the kgateway repo.
- **Two decoders from a written spec.** Two archive readers drift, and each needs its own security fixes.

The new module has its own repo, `github.com/DuncanDoyle/kgwbundle` (O1, created by the owner), and is a new program component. It depends on the standard library and a YAML package only, and is Apache-2.0 like the other components.

**Ownership without a loop.** The modules form a diamond: kgwctl → Snellius → `kgwbundle`, and kgwctl → `kgwbundle`. kgwctl owns `kgwbundle` because it is the only writer (program Component roles). kgwctl never waits on Snellius for a format change, and Snellius never waits on kgwctl for an engine change. Both consumers share one `kgwbundle` version, so three rules apply:
1. Changes are additive within a major version; readers ignore unknown fields. A breaking change needs a new major version and a `decisions.md` entry.
2. Snellius's bundle converter is tested against the module's conformance fixtures (`testdata/conformance`), so a new tag can't break it silently.
3. Each tag is recorded under E16 in the program file.

**Wire types, not collector types (DD-2).** kgwctl's `pkg/bundle` types (`Source`, `Replica`, …) use Kubernetes types (`types.UID`, `corev1.PodPhase`) and `Op` with its own text encoding. Aliasing them to a dependency-light module would either pull in Kubernetes or break downstream collector code. So `pkg/bundle` keeps its public types, `ValidatePath` and `ErrInvalidPath` unchanged (D-009). The format module defines its own wire types with plain fields (`UID string`, `Phase string`, `Operation string`). kgwctl converts at the manifest-writing boundary, and the manifest JSON stays byte-identical apart from added fields: `Op` converts through its text encoding and is omitted at zero, `omitzero` on nested structs and times is kept, and the envelope's key order and encoder settings don't change.

Agreed with the Snellius session (2026-11-29): (c) and (d) land in Snellius's bundle-mode phase, right after its Phase 9, as its first sub-phase. Snellius estimates `v0.11.0` if Phase 9 ships as `v0.10.0` (O2). Snellius designs that API; §7 lists kgwctl's requirements only.

## 3. Behaviour

### 3.1 Commands and flags

`kgwctl bundle` (existing) gets no new flags. Alert context was dropped (D-038).

New: `kgwctl bundle analyze <archive>`:
- `<archive>` is a path or `-` for stdin.
- `-o text|json|yaml`, default text.
- `--max-size`: cap on the uncompressed archive, default `1Gi` *(our call)*; members keep their size-class caps (§4.4).
- It makes no Kubernetes API request and needs no kubeconfig.

### 3.2 Requirements (input → output)

| # | Input | Output |
|---|---|---|
| R1 | A bundle from kgwctl `v0.1.x` (no format version) | Read as format `0` through a written legacy mapping. The report lists the inputs that format lacks. A legacy bundle over the member limit (§4.4) is refused under R3 with that reason. |
| R2 | A bundle with a newer major format version than the reader knows | Exit 2, stdout empty, stderr: "bundle format N is newer than this kgwctl supports". |
| R3 | A malformed or hostile archive: a link, `..`, a second root, a duplicate name, a member over its cap, a total over `--max-size`, too many members, a gzip bomb, trailing data or a second gzip stream, a deep or invalid manifest | Exit 2, stdout empty, the reason on stderr. No file is written to disk. A payload member that fails the shared bounded decode (deep JSON, YAML aliases, over the structural budget) is not a hostile archive: it is an unusable item listed in coverage (§4.4, D-039). |
| R4 | A readable bundle | A header: format version, the kgwctl build that wrote it, capture start and end, scope (namespaces, installs, `--all-controllers`, `-n`, `--no-endpoints`). |
| R5 | *(removed: alert context, D-038; numbers kept)* | — |
| R6 | Items and collectors with a status other than `ok`, omitted manifest entries, a cut or placeholder manifest | Coverage lists each with path, status and reason, collector statuses (including `partial`), the omission counters and scope exclusions per kind and reason. |
| R7 | A Pod-sourced item (one whose source names a Pod) that is truncated, inconsistent (§4.2) or whose identity is not `verified`; any item that is truncated or inconsistent | Listed in coverage and not used as evidence. Items without a Pod source (resources, workloads, the check report) have no identity to verify. |
| R8 | `check/check.json` committed and consistent | Its findings are shown as "recorded at capture", with the check time, its own `incomplete` flag and the producing kgwctl and Snellius versions when the bundle has them. |
| R9 | `check/check.json` absent or not usable | Coverage says so. No recorded findings are invented. |
| R10 | A proxy replica with a usable config dump (§6.4) | Per replica: listener states (active, warming, draining, rejected) with Envoy's own error details, including an active listener that kept serving after a rejected update. Route joins and controller convergence are shown as `unknown` (§6.4, E14). |
| R11 | A replica in the inventory whose dump is not usable | The replica is listed with the reason. |
| R12 | 4c.4: Snellius offline API available | Findings "recomputed offline" are shown next to the recorded ones. Hold-based codes read "corroborated, not established". Inputs the bundle lacks give "could not check". Differences are classified (§7). For Snellius `v0.10.0`, see §15: no code is held, so nothing reads "corroborated, not established" yet. |
| R13 | `-o json` or `-o yaml` on a readable archive | One envelope, `kind: BundleAnalysis`, in `kgwctl.kgateway.dev/v1alpha2` (additive kind, §6.3). The coverage verdict is present for exit 0, 1 and 2 alike. An unreadable archive (R2, R3) prints no envelope. |
| R14 | Exit codes | See §3.3. |

### 3.3 Exit codes (DD-3)

**Evaluated evidence** is what this version of the command decides from. In 4c.3 that is the manifest, the recorded check report, and the listener evidence of every inventoried proxy replica. From 4c.4 it adds the inputs of each offline check. Everything else is shown in coverage and listed as "not evaluated by this version".

The gap rule is **deliberately conservative** *(our call)*: it doesn't try to attribute a failure to the evidence it affects. A **gap** is any of:
- any record in the manifest whose status is not `ok`: items (including the proxy inventory and install detection), collectors and replicas, whatever produced them, including collectors left out with `--skip`. `--no-endpoints` produces no record and is not a gap in 4c.3, which evaluates no Envoy endpoint evidence; it is shown in the header. It only leaves out Envoy's EDS data and `clusters.txt`; Kubernetes Services and EndpointSlices are still collected (§5.1). From 4c.4, each check's offline availability follows its own inputs, so a check that reads EndpointSlices (KGWUI-023) is not affected;
- a manifest that was cut (any omission counter above zero), truncated or a placeholder, or finalized as anything other than `complete`;
- the check report missing, inconsistent or `incomplete`;
- an inventoried proxy replica without a usable dump (§6.4), or whose listener section is missing, skipped or malformed;
- a proxy inventory outcome (`proxyInventory`) that is missing from a whole format-1 manifest, failed, invalid, or whose replica count differs from the listed replicas; `{status: ok, replicas: 0}` is the successful empty list (D-040);
- lost or unreliable metadata and payloads (D-040): format-0 missing inputs; a missing, invalid or clipped `run.log`, `errors.txt` or `redactions.json` (including a partial entry); a format-1 manifest without `memberLimit`; an unlisted payload member; a built-in collector without a record; a collector with late writes; a dropped duplicate record; a payload that fails the shared decode or its typed shape (D-039); and a recorded report with an unknown schema version, a field of the wrong type, a field repeated in an object the Check schema defines, counts that disagree with its findings or a finding of unknown severity;
- from 4c.4: a check that reads "could not check". §15.6 narrows this to the offline branches 4c.4 evaluates and adds the offline run's own gaps.

So exit 0 is rare and strong: every record is `ok`, the manifest is whole, and nothing found a problem. A bundle with denied logs, failed stats or skipped collectors exits 2 when nothing is found, and its coverage says why. Scope exclusions are deliberate and are not gaps; they are shown. A bundle with no proxy replicas (a successful, empty proxy list) is not a gap. A route join that reads `unknown` (§6.4) is never evaluated, so it is not a gap.

Precedence, first match wins *(our call)*:

| # | Condition | Exit |
|---|---|---|
| 1 | The archive can't be read (R2, R3) | 2 |
| 2 | At least one finding of severity warning or error: recorded, recomputed, or a listener with Envoy error details (status `rejected`, or any status with `error_state`, such as an active listener that kept serving after a rejected update). Info findings don't count, as in `check` (`internal/view/check.go:200`). From 4c.4, "corroborated, not established" counts (none on Snellius `v0.10.0`; the exact 4c.4 rule is §15.6). | 1 |
| 3 | At least one gap | 2 |
| 4 | Otherwise | 0 |

This order differs from `check`, which returns 2 for failed required access before counting findings (`internal/app/check.go:302`). A bundle is read after the fact: a problem it shows is the actionable answer, even when other evidence is missing. Scripts read the coverage verdict from JSON for the gaps. Exit 0 certifies: no warning or error in the evaluated evidence and no gap anywhere in the bundle. It never certifies checks this version doesn't evaluate.

### 3.4 What changes for users

- `kgwctl bundle` writes a format version, and more inputs (§5). Existing paths keep their meaning; readers that ignore new files keep working.
- `check/check.json` gains the producing versions (additive fields).
- A new command, `bundle analyze`.
- RBAC: no new rules. The reader role already grants `namespaces`, `endpointslices` and `customresourcedefinitions` (`docs/rbac.yaml:39-52`).

## 4. Format module (`kgwbundle`)

### 4.1 Content
- Wire types for the manifest, item, source, replica, container, statuses, scope, install, discovery scope, window and exclusions (DD-2).
- A format version: `formatVersion` in the manifest, starting at `1`, separate from the envelope's `schemaVersion`. Minor additions keep the major version; a reader ignores unknown fields. The reader limits in §4.4 are part of the format version: a change to them is a format change.
- The legacy mapping for format `0` (kgwctl `v0.1.x`).
- The replica evidence rule (§6.4) and the redaction rule (§5.5), as documentation and as functions both consumers call.
- Conformance fixtures: writer-produced bundles that both readers must decode the same way, plus hostile ones (R3).

kgwctl keeps the collectors, the `Sink` and `Collector` interfaces, `Env`, redaction and its public `pkg/bundle` types (DD-2).

### 4.2 Format metadata
The root files `manifest.json`, `redactions.json`, `errors.txt` and `run.log` are format metadata, not items. The reader knows these paths, decodes them under their own caps, and reports for each: present, valid, and truncated or clipped. A normal archive has no unlisted payload.
- A missing or invalid manifest makes the archive unreadable (R3).
- A missing, invalid or clipped `redactions.json` makes the §5.5 rule treat every file as unreliable.

### 4.3 Reconciliation of manifest and members
The writer can record several attempts for one path (an `ok` record and a `dropped` duplicate, `internal/bundle/staging.go:52`), cut manifest lists, or write a minimal or placeholder manifest. The reader keeps all of it:
- Per path it returns every record, and marks the committed one: the record whose status is `ok` and whose member exists with the recorded size.
- An `ok` record with a missing or size-mismatched member is `inconsistent` and never evidence.
- A payload member with no record is `unlisted`. Analysis doesn't use it as evidence. When the manifest was cut, coverage shows the omitted counts next to the unlisted members.
- A Pod-sourced item joins to a replica on namespace, Pod and UID, matched against the manifest's replica inventory; identity `verified` alone is not enough.
- Collector statuses, the omission counters, `truncated` and the finalization state are exposed for coverage (§3.3).

### 4.4 Reader limits
- Streams the tar.gz in memory; never extracts to disk. Reads the archive to the end: checks the gzip trailer and rejects trailing data and a second gzip stream.
- Rejects non-regular members (links, devices), paths outside the single root, `..`, case-insensitive duplicates and file/folder clashes.
- **One payload cap.** Every payload member, whatever its path, is capped at the largest writer payload cap, 64Mi (`internal/bundle/stage.go:40-44`). A valid writer artifact, built-in or downstream, is never rejected; the total cap bounds the archive. Format metadata gets fixed reader ceilings at least as large as the writer's largest footer reserve (manifest 4Mi; the others pinned in the module, independent of the writer's scaling for small budgets).
- **Member count.** At most 200 000 logical tar entries *(our call)*, counting files and not PAX or other extended headers. The writer reserves 4 for the format metadata, so it refuses to commit more than 199 996 payload members. It enforces this from the first writer that emits format 1 (4c.1), and records the refusal in a top-level manifest field (`memberLimit: {limit, refused}`) that survives manifest bounding, like the omission counters. A legacy bundle over the limit is refused (R1).
- Caps the total uncompressed bytes (caller-set).
- Bounds decoding: JSON and YAML depth, YAML aliases, object count. Format metadata that fails these bounds rejects the archive (R3). A payload member that fails them is an unusable item, a coverage gap, and its siblings stay usable (D-039). Config dumps pass a shared JSON depth and node pre-check before any parser sees them.
- The structural budget (nodes, mapping width) is set against a measured peak memory per decode, not cumulative allocation. Kubernetes-object payloads allow no YAML aliases. The writer applies the same structural limits when it commits an object and records an object over them as a gap (D-039).
- The same limits apply to a path and to stdin.

## 5. Bundle additions (kgwctl writer)

### 5.1 Inputs for the checks
All additions stay inside the existing capture boundary: the run's namespace bound (`-n`) and the discovery scope (Phase 4 design §8.1). Evidence outside it is reported as "not collected (outside the run's bound)", never collected.

| Addition | For | Notes |
|---|---|---|
| Namespaces: name and labels only | KGWUI-004, 007, 009 (scope) | the namespaces the run collects from |
| EndpointSlices and Services | KGWUI-013, 023 | in workload namespaces plus the backend namespaces the existing workload selection already adds (`internal/app/bundle_scope.go:206`), within the `-n` bound |
| Served kinds: group, version, resource, kind, namespaced; discovery failures | KGWUI-008, 014 hints | the API server's view, so an empty kind still leaves a trace |
| Gateway API CRDs: name, served versions, bundle-version and channel annotations | KGWUI-022 | metadata only, no schemas |
The event lookback start is already recorded (`Window.Since`); capture start is `Window.Start`.

### 5.2 Deferred to 4c.4: list accounting and observation times
The offline checks need two facts the writer can't yet record faithfully:
- **What a list proves.** An empty successful list writes no item, exclusions lose their namespace, and a write can fail or be dropped after staging (`internal/bundle/collect/resources.go:220`, `sink.go:186`, `commit.go:83`). Telling "none found" from "not collected" per kind needs accounting from the list attempt through archive placement, frozen at seal, for resources and workloads alike.
- **When each observation was made.** `capturedAt` is staging time, and a collector's reads can span minutes, so collector intervals don't bound the skew between two observations.

Both are designed in §14 (proposed sub-phase 4c.5), from the needs the Snellius offline API states (Snellius §7.3 and §11). 4c.3 doesn't evaluate them, so the conservative gap rule (§3.3) covers their absence.

### 5.3 Format version, manifest and check report
- `formatVersion: 1`, the build that wrote it, and the additions above. The minimal and placeholder manifests (`internal/bundle/manifest.go:299`, `footers.go:38`) keep `formatVersion`, so a bounded format-1 bundle never reads as format 0.
- The recorded flags keep `--no-endpoints`, which §6.4 reads.
- `check/check.json` gains `producer: {kgwctl, snellius}` versions.

### 5.4 Alert context
Removed (D-038). The manifest has no `alert` field.

### 5.5 Redaction
`redactions.json` already lists rule, location and count per file, without values (D-026). Its locations aggregate array elements and map keys, a file entry can carry `findingsOmitted`, and the footer can omit whole files. No new locator format is added *(our call)*. Instead, a conservative rule, implemented once in the format module:
- A file is **unreliable for message parsing** when its item has `redactions > 0` and its footer entry has a pattern hit at a condition message, a label value or a Prometheus sample, or has `findingsOmitted > 0`, or is missing, or `redactions.json` is not usable (§4.2).
- A file with `redactions == 0` had no rewrite and is reliable.

Message-parsing checks (KGWUI-013, 015) treat an unreliable file's messages as unknown. What is redacted doesn't change.

## 6. `bundle analyze`

### 6.1 Flow
1. Read the archive with the format module (§4). Stop on R2 or R3.
2. Build the header (R4) and coverage (R6, R7).
3. Show the recorded report (R8, R9).
4. Analyze each inventoried proxy replica with xdsview (§6.4).
5. 4c.4: run the Snellius offline API and compare (R12, §7).
6. Render text or the `BundleAnalysis` envelope; set the exit code (§3.3).

### 6.2 Text
Sections in order: Bundle (header), Coverage, Findings recorded at capture, Proxies, Not evaluated, and in 4c.4 Findings recomputed offline plus Differences. Each section says when it is empty. Exact wording is left to the builder within these rules.

### 6.3 JSON
`kind: BundleAnalysis`, fields: `bundle` (format, producer, capture window, scope), `coverage` (verdict, gaps, items, collectors, omissions, `memberLimit`, exclusions, format metadata state, missing inputs for format 0), `recorded` (the saved `Check` item as written, plus its producer), `proxies` (per replica: identity, usable, reason, listeners, `routes: unknown`, `convergence: unknown`), `notEvaluated`, `recomputed` and `differences` (4c.4; absent before). Recorded and recomputed findings are never merged into one list.

### 6.4 Replica evidence rule
A config dump is usable when it is the committed record for its path, its member is consistent, it is not truncated, and its source matches an inventoried replica by namespace, Pod and UID with identity `verified`.

From a usable dump, `bundle analyze` reports listener-level evidence only: each listener's ordinal ID, name, status, `Updating`, `Draining`, last update and Envoy's own error details (`error_state`, also on an active listener).

**How it is read (DD-4).** kgwctl calls xdsview's parser in a listener-only mode, `Options.ListenersOnly` *(requested of xdsview, O5)*:
- It skips HCM, route join and ECDS work. So no name matching or content comparison runs, and memory grows with the listener section only, not with route trees times subscribers (`xdsview parser.go:600`, `1507`).
- It decodes each dynamic and static listener entry on its own. A null, empty or malformed entry gets an entry-level warning, instead of becoming a zero-value "active" listener (`parser.go:101`, `486`) or dropping the whole list.
- It marks the snapshot as listeners-only, so no consumer can mistake it for a full parse; the routes and ECDS sections show as `ignored` in coverage.
- Listener IDs keep their position in the dump, so a skipped entry leaves a hole (L0, L2) and later IDs don't shift.
- It reports which `ListenersConfigDump` section the listeners came from (`Coverage.Listeners`, -1 for none). xdsview `v0.9.0` uses the last listeners section and never falls back: when that section fails to decode it reports -1 and no listeners. kgwctl uses the evidence only when it comes from the last listeners section and that section decoded. A fallback to an earlier section, should a parser ever do one, is a gap *(our call)*.

Shape agreed in principle with the xdsview session (2026-11-29): additive in one minor release; per-entry decode is a fix in its own right.

The xdsview session confirmed (2026-11-29) that today's join never changes a listener's ID, name, state or error: IDs are ordinal in dump order and status comes from which state field exists. Listener-only mode keeps those fields identical to a full parse; an xdsview test pins that.

**When the listener evidence counts.** The used section must be the last listeners section in the dump, and it must have decoded. Every valid entry in it is evidence: a listener with `error_state` is a finding (§3.3) even when another entry was skipped. A skipped entry, a missing section, a section that failed to decode, or a fallback to an earlier section makes the replica's listener evidence incomplete, which is a gap (§3.3). Warnings from an earlier, replaced section don't count against the used one. Redaction keeps the JSON type of every field the listener decode reads (names, state objects, `error_state`, addresses); credential fields keep their D-026 handling, which those fields don't include. A writer test pins it. A format-0 dump whose listener section fails to decode is a gap like any other.

Route joins are not decided from a bundle *(our call)*:
- Redaction rewrites strings into placeholders. Two different values can become the same placeholder, and xdsview joins route configurations by name and compares inline and static route configurations by content (`xdsview parser/parser.go:591`). A false match would attach the wrong routes; a false mismatch would claim `rds-missing`.
- `redactions.json` can't prove a join key untouched: clean files have no footer entry, join fields are not in its location allowlist (`internal/redact/fields.go:34`), and entries can be clipped.
- So `rds-missing`, `rds-ambiguous` and routes attached to listeners read `unknown` for every replica. kgwctl never shows, compares or hashes a value the parser derived from matching redacted strings.
- Deciding joins offline needs placeholder-aware parsing in xdsview, or join keys that redaction never rewrites. That is a later cross-repo ask, outside 4c.
- A bundle taken with `--no-endpoints` has no EDS section; endpoint evidence reads unknown.

Convergence with the controller is never decided from a bundle (E14).

## 7. Offline recompute (4c.4, after the Snellius release)

Snellius designs the offline API in its bundle-mode phase; these are kgwctl's requirements for it. The owner approves both designs. How `bundle analyze` uses Snellius `v0.10.0` is in §15 (proposed).
- **Input:** the format module's reader result, including the discovery scope and exclusions, so out-of-scope objects read as excluded, not absent. No kubeconfig, no discovery client. The snapshot builder also takes plain objects and facts, not only an archive, so Phase 5 can overlay manifests on a live baseline without building an archive.
- **Time:** `Now` is the capture end in the manifest *(our call)*; fresh engine state; one `Compute`; the clock never advances.
- **Writer accounting (§5.2), designed with this API:** per kind and listing domain, what a list proves (`complete` with a count that may be 0, `filtered`, `incomplete`, `failed`, `not attempted`), tracked from the list attempt through archive placement and frozen at seal, for resources and workloads. And observation times narrow enough that a check can bound the skew between the observations it joins; when it can't, the check reads "could not check". Missing or clipped accounting leaves the affected inputs unknown.
- **Holds:** hold-based codes return "corroborated, not established" with the evidence that would establish them (for KGWUI-023: the Service, port and endpoint counts, not only a pending count, `snellius pkg/health/endpoints.go:145`).
- **History:** branches that need history (event deltas, reject growth, counter growth) return "could not check". Instant branches of mixed checks still decide (KGWUI-024: the withheld signal decides, the release branch can't, `pkg/health/withheld.go:138`).
- **Coverage:** inputs the bundle lacks map to unknown access, never to empty. KGWUI-004 stays undecided offline whenever routes were filtered, a list failed, or `-n` bounded the run.
- **Versions:** the result carries the Snellius version.
- **Differences** between recorded and recomputed:
  - `changed`: both decided, with a different result;
  - `cleared offline`: recorded, and the offline run decides clean from the same evidence;
  - `undecided offline`: recorded, but the offline run lacks evidence or hits a hold;
  - `new offline`: recomputed only, e.g. a newer rule.

## 8. Testing

- **Format module:**
  - conformance fixtures; hostile archives (R3, including trailing data, a second gzip stream, the member count);
  - legacy format `0` (a real `v0.1.1` bundle from the kind cluster);
  - round trip writer → reader, on a path and on stdin;
  - reconciliation (§4.3: duplicate records, `ok` without member, unlisted member, cut manifest), format metadata states (§4.2);
  - the payload cap: writer-produced members at their largest allowed size are accepted at their exact paths, including a 16Mi `stats.txt` and a downstream `Text` artifact at a built-in `metrics.txt` path; the member count at 199 996 payload members plus metadata is accepted, one more is refused;
  - the §5.5 rule: clean file, unrelated redaction, message redaction, `findingsOmitted > 0` without a visible matching finding, missing footer entry, clipped `redactions.json`.
- **kgwctl compatibility:**
  - `make test` builds a downstream collector package (a normal `_test` package, not under `testdata`) that uses `pkg/bundle`'s typed fields, `ValidatePath` and `errors.Is(err, ErrInvalidPath)` (DD-2);
  - manifest bytes, old writer against new, for populated, zero-value, minimal and placeholder manifests: equal apart from the added fields.
- **kgwctl writer:** the additions in §5 in the extracted-archive tests; `-n` still bounds them (a backend in another namespace is not collected under `-n` and is reported); config dump redaction keeps JSON types; minimal and placeholder manifests keep `formatVersion`; the member-count refusal and its manifest reason.
- **`bundle analyze`:** goldens for text, JSON and YAML on writer-produced fixtures: clean; reader role only; a rejected listener; an active listener with `error_state`; a dump with redactions (routes `unknown`, listeners shown); a dump whose route section is missing (routes `unknown`); a dump with an empty listener section (no gap), a missing listener section and a listener section that failed to decode (gaps); a failed proxy inventory and a successful empty one; `--no-endpoints`; a dropped oversize config dump; a truncated `ok` log; identity changed; a cut manifest; `v0.1.1`. Exit codes per §3.3, one test per gap kind without a finding to mask it (including failed stats with usable dumps, and omissions confined to logs, both exit 2 by the conservative rule), R2 and R3 with empty stdout.
- **Live:** `hack/live-check.sh bundle-analyze` on kind `kgwctl-live`: capture, analyze offline, check the header and the proxies section.
- **4c.4:** the cases of §15.10 on Snellius `v0.10.0`. The rest of this bullet moves to the later sub-phase (D-041): fixtures with independent expectations for KGWUI-023 (corroborated, not established), KGWUI-024 (withheld decides, release undecided), KGWUI-004 (recorded, undecided offline because routes were filtered), a `cleared offline` case and a join whose observations exceed the check's tolerance although the collector intervals overlap; writer accounting for an empty successful list, a filtered object, a denied list and a member dropped at commit; parity with Snellius on the shared fixtures.

## 9. Dependencies

- New module `kgwbundle` (O1): tagged before kgwctl pins it, and registered under E16 before a kgwctl release uses it. Each later module change gets its own tag, pin and E16 update.
- xdsview `v0.7.3` (kgwctl#19) for 4c.1. For 4c.3, an xdsview minor with `Options.ListenersOnly`, per-entry listener decode and warnings for the used section (§6.4, DD-4, O5).
- 4c.4 waits on the Snellius release with the offline API (O2).

## 10. Risks

| Risk | Mitigation |
|---|---|
| A partial bundle reads as clean | §3.3 conservative gap rule; coverage per item and collector; "not evaluated" listed |
| The conservative rule makes exit 0 rare | intended: exit 0 certifies a whole bundle; coverage says what to recapture |
| A hostile archive | §4.4 limits and path rules; fixtures |
| Recorded and recomputed findings disagree and confuse users | separate lists, classified differences, both producer versions |
| The format contract drifts between writer and readers | one module, a format version that includes the limits, conformance fixtures |
| Pod name reuse joins the wrong evidence | join on namespace, Pod and UID (§4.3) |
| Redaction creates a false route match | no route joins from bundles (§6.4) |
| Users expect `rds-missing` from a bundle | "routes: unknown" with the reason in text and JSON; a later cross-repo ask |
| Owner declines a new repo | fall back to Snellius `pkg/` for the format, with kgwctl approving format changes (O1) |

## 11. Proposed sub-phases

| Sub-phase | Content | Waits on |
|---|---|---|
| 4c.1 | the format module: wire types, format version, member limit in the writer, metadata, legacy mapping, reconciliation, safe reader, evidence and redaction rules, fixtures; tag `v0.1.0`; kgwctl writer converts to it; register under E16; xdsview `v0.7.3` | O1 |
| 4c.2 | bundle additions (§5.1), check-report producer; module `v0.2.0` with the new fields; pin; E16 update | 4c.1 |
| 4c.3 | `bundle analyze`: header, coverage, recorded report, proxies; text, JSON, YAML, exit codes. Release milestone *(our call: `v0.2.0`)* | 4c.2; xdsview listener-only minor (O5) |
| 4c.4 | offline recompute and differences on Snellius `v0.10.0` (D-041) | Snellius offline API (O2) |
| 4c.5 (D-042) | writer fields of kgwctl#24 (§14), including the writer accounting of §5.2; kgwbundle `v0.3.0`, E16 update | field 5 waits on Snellius `v0.10.0` |

Phase 4c closes after 4c.4, not at the 4c.3 release: D-037, E16 and Phase 5 need the snapshot built from a bundle. If the owner moves 4c.4 to a later phase (O3), a `decisions.md` entry records it and names what Phase 5 then waits on.

## 12. Left to the builder
Exact text wording, the internal package layout in kgwctl, and golden file names.

## 13. Open items (owner)
All decided by the owner on 2026-11-29.
- **O1.** The owner created `github.com/DuncanDoyle/kgwbundle`; registered as a program component owned by kgwctl (kgateway-tooling `1d4de95`).
- **O2.** Yes. Snellius tags (c)+(d) as a library-only minor after its first bundle-mode sub-phase; 4c.4 starts from that tag.
- **O3.** Yes: release `v0.2.0` at 4c.3; Phase 4c stays open until 4c.4.
- **O4.** Confirmed: `--max-size 1Gi`, 200 000 members, the exit precedence and the conservative gap rule (§3.3), `Now` = capture end, the conservative redaction rule (§5.5), and no route joins from bundles (§6.4).
- **O5.** Yes: filed as [xdsview#33](https://github.com/DuncanDoyle/xdsview/issues/33). 4c.3 waits on that xdsview minor.

## 14. Bundle writer fields (sub-phase 4c.5, kgwctl#24)

r13, 2026-12-09, author Claude (Opus 5.5). Status: approved by the owner 2026-12-10 (D-042, §14.12). r2 takes the round-1 Codex review ([`reviews/4c.5-design-codex.md`](reviews/4c.5-design-codex.md)), r3 round 2 ([`-r2`](reviews/4c.5-design-codex-r2.md)), r4 round 3 ([`-r3`](reviews/4c.5-design-codex-r3.md)), r5 round 4 ([`-r4`](reviews/4c.5-design-codex-r4.md)), r6 round 5 ([`-r5`](reviews/4c.5-design-codex-r5.md)), r7 round 6 ([`-r6`](reviews/4c.5-design-codex-r6.md)), r8 round 7 ([`-r7`](reviews/4c.5-design-codex-r7.md)), r9 round 8 ([`-r8`](reviews/4c.5-design-codex-r8.md)), r10 round 9 ([`-r9`](reviews/4c.5-design-codex-r9.md)), r11 round 10 ([`-r10`](reviews/4c.5-design-codex-r10.md)), r12 round 11 ([`-r11`](reviews/4c.5-design-codex-r11.md)), r13 round 12 ([`-r12`](reviews/4c.5-design-codex-r12.md)). Sources: kgwctl#24, Snellius bundle-library design §5, §6.4, §7.3 and §11 at `3c40b17` (branch `duncandoyle/bundleLibrary`), D-041, and a map of the writer code at `80e9817`. Items marked *(our call)* are the author's choices.

### 14.1 Why and scope
Snellius promotes offline checks beyond KGWUI-005 and the controller case of KGWUI-021 only when the bundle proves what a list held, when each read happened, that redaction left the labels a join uses unchanged, and that no other install competes (Snellius §7.3). This sub-phase makes `kgwctl bundle` write those facts and makes kgwbundle `v0.3.0` expose them. It also takes the Snellius session's ask for an end-to-end writer fidelity test (2026-12-04), and states the numeric contract it asked about (§14.8).

In scope: kgwctl#24 fields 1–6 (D-041 named 1, 2, 4, 5, 6; this amendment proposes field 3 as well, §14.5), D-160 candidates 1 (pages received) and 3 (exclusions per namespace). Out of scope: D-160 candidate 2 (per-collector read accounting), any offline decision (Snellius owns them), the offline recompute (4c.4), and new evidence for downstream collectors.

Anti-goals: no new API request kinds or verbs; no change to what is redacted apart from booleans (§14.5); no field that copies object data into the manifest; no change to `bundle analyze` exit rules.

### 14.2 Format rules
- All additions are additive to format `1`: `formatVersion` stays `1`, readers ignore unknown fields (kgwbundle `doc.go:44`).
- **Presence.** A writer that records a fact says so in `Manifest.Guarantees []string`: `lists` (list outcomes and read windows), `install-detection` (field 4), `labels-marked` (field 3). A fact without its guarantee is unknown, so a `v0.2.x` writer and a new writer that listed nothing are told apart. `Guarantees` is a short fixed list; the minimal and the placeholder manifest keep it.
- **Bounding.** `Lists` and `Scope.Found` are bounded like the existing lists (`manifest.go:232`), counted in `ListsOmitted` and `FoundOmitted`. The minimal manifest keeps the counters. The placeholder drops both lists, so the facts read unknown. kgwbundle's manifest validation (`metadata.go:96`) checks the new counters and fields like the existing ones; a malformed new field makes that fact unknown, not the manifest unreadable.
- **No change to verdicts.** `bundle analyze` keeps its conservative gap rule (§3.3): the new facts are shown in coverage, and the coverage verdict and exit codes of every existing fixture stay the same (tests assert both).

### 14.3 Field 1: list outcomes
`Manifest.Lists []ListOutcome`. One outcome per built-in LIST that produces a population, registered when the collector decides to list:

| Field | Meaning |
|---|---|
| `id` | short, unique in the bundle (`l1`, `l2`, … *(our call)*) |
| `group`, `version`, `resource`, `kind` | the request: group, served version and resource (plural) as sent, and the kind discovery gave for it, so an empty list still names what was asked |
| `domain` | `namespace` (one namespace), `all-namespaces` (a namespaced kind listed cluster-wide) or `cluster` (a cluster-scoped kind) |
| `namespace` | for `domain: namespace` |
| `shape` | `object` (whole objects), or `projection` for the Namespace file (name and labels) and `crds.json` (metadata only) |
| `status` | `complete`, `filtered`, `incomplete`, `denied`, `failed`, `not-attempted` |
| `reason` | machine token for `incomplete`, `denied`, `failed`: `dropped`, `late`, `in-flight`, `no-body`, `undecodable`, `error-after-page` |
| `pages` | pages whose objects the writer decoded and accounted before seal |
| `bodyReceived` | whether any response body with objects arrived, even one that did not decode |
| `listed` | objects the API returned in those pages |
| `written` | objects in members placed in the archive (`commit.go:72`) |
| `members` | members due for this list, empty files included: fixed when the collector accounts the last page, before its sink calls, so seal cannot hide a due file |
| `excluded` | `[{namespace, reason, count}]`: the writer's filters (`env.Keep`, the Events window, the CRD filter), per namespace |
| `filters` | the filters applied, even when nothing matched: `keep`, `since` (with `Window.Since`), `gateway-api-crds` |
| `listKind` | the `kind` of the list envelope the server returned, so a consumer can compare it with a CRD it holds |
| `observed` | `{start, end}`: the first page's request sent, the last accounted page's answer received |

**Writer status rules**, applied when the manifest is built after seal:
- `complete`: every page answered, nothing excluded, no `since` filter, `written == listed`. A `keep` check that excluded nothing still gives `complete` (r3: the normal capture path runs `Keep` on every resource, `bundle_scope.go:101`, and a lossless route list must qualify for KGWUI-004). With `listed: 0` it claims the domain empty.
- `filtered`: every page answered, something excluded or a `since` filter applied, and `written + Σ excluded == listed`. Events are always `filtered` (`since`), as Snellius §5.3 requires, even with no exclusion.
- `incomplete`: every page answered, but fewer than `members` members were placed, or `written + Σ excluded < listed`: a write failed, was dropped at placement, or was late at seal. Member loss is checked first and wins over `complete` and `filtered`.
- `denied` (a 403 on any page) or `failed` (another error or the deadline).
- **Success fields are required.** For `complete`, `filtered` and `incomplete`, `pages ≥ 1`, `bodyReceived: true`, `listed`, `written`, `members` and a non-zero `observed` must be present; a missing or `null` one makes the outcome invalid.
- **Seal.** Seal freezes every outcome under the writer's lock; later answers change nothing. A request sent but not accounted at seal is `failed`, reason `in-flight`, with the pages accounted so far; this includes seal winning after page 1 returned a continuation token and before page 2 was sent. A list registered but never sent is `not-attempted`.
- **The page must be a LIST.** client-go decodes a response into `UnstructuredList`, accepts a single object without `items` as an empty list, gives a missing or `null` `items` an empty slice, and turns a non-string `metadata.continue` into an empty token (apimachinery `unstructured/helpers.go:476`); a partial read could then pass as complete. So the writer checks each raw page body before decoding *(r6)*: `items` is present and an array (not `null`), and `metadata.continue` is absent or a string. The envelope must also name what was asked for *(r7)*: `apiVersion` equals the requested group version; for a built-in kind, `kind` is `<Kind>List`; for a custom resource, whose `listKind` may be anything, `kind` is non-empty and not the item kind itself. A non-empty page is tied to the requested kind by its items' kinds; an empty custom-resource page is tied to nothing (below, r12). Each raw item's `apiVersion` and `kind`, when present (custom resources carry them, built-in list items usually do not), must match the request; this check runs before the collector normalizes the object (`resources.go:247`, `workloads.go:133`, `install.go:99`). A body that fails fails the read with reason `undecodable` and `bodyReceived: true` (no fallback).
- **No response versus a bad response.** client-go's `List` folds transport, body read and decode into one error, so the writer observes the boundary itself: the dynamic client it lists with gets a wrapping `RoundTripper` that records, per request, the status code and the body bytes read. `bodyReceived` is true when a 2xx response delivered at least one body byte. A reader may fall back to another read of the same objects (D-160 candidate 1) only for `denied` or `failed` with `pages: 0` and an explicit `bodyReceived: false`: an error status or a transport failure before any 2xx body byte. A 200 that sent part of a page and then timed out has `bodyReceived: true` and never allows it; nor do `undecodable`, `in-flight`, `error-after-page`, or an outcome whose `bodyReceived` is missing (the boundary was not observed).

**What a reader may conclude.** The writer's status is a claim about placement, not proof of what survives in the manifest. kgwbundle exposes, per valid outcome, its committed usable members (records naming the list, `ok`, present at their size, not duplicates). A list proves its population only when exactly `members` committed usable members name it, and the consumer, decoding them, finds exactly `written` entries that pass the identity check of the outcome's shape. A resource list with `listed: 0` places no member (`members: 0`); a per-namespace workload list places an empty file, so its loss is visible. The identity checks per shape:
- `object`: the expected group, version and kind; the outcome's namespace (or, for `all-namespaces`, the namespace of the member's path); a unique namespace/name pair and a unique non-empty UID. The same name in two namespaces is fine.
- `projection`, Namespaces: one `namespace.yaml` per namespace, its name equal to the path's namespace, names unique (the file has no UID, `workloads.go:118`).
- `projection`, CRDs: rows of `crds.json` with unique non-empty names (no UID, `api.go:144`).
- **Empty custom-resource lists never prove emptiness** *(r12)*. An empty response names no object, so nothing in it shows which CRD served it: a CRD replaced during capture (another kind or scope at the same group, version and plural), or an API server replica whose CRD cache lags, answers the same way. Rounds 9–11 tried to bind it with `crds.json` rows and then CRD reads around the LIST; each could be defeated. So a custom-resource outcome with `listed: 0` never proves its domain empty, whatever its status. Only built-in kinds can, and only by an explicit list in kgwbundle *(r13)*: `v1` `pods`, `services`, `events` (namespaced) and `namespaces` (cluster), `apps/v1` `deployments` (namespaced), `discovery.k8s.io/v1` `endpointslices` (namespaced), matched on group, version, resource and the outcome's domain. Any other identity, a CRD with a conventional `<Kind>List` included, reads unknown when empty. The writer records the outcome the same way for both; only this one reader rule tells them apart. A non-empty custom list is tied by its items' kinds and namespaces. Snellius reads custom-resource lists as `NotCollected` in `v0.10.0` anyway (D-158); a later promotion that needs "no such object" for a custom kind has to find other evidence.

A cut record, a dropped namespace file (one partition of an `all-namespaces` list included) or a cut manifest then reads as not proven, whatever the status says. kgwbundle validates the arithmetic and the required success fields, unique IDs and `start ≤ end`; an outcome that fails is unknown.

**Item references.** An item's `list` that names no valid outcome, or is malformed, makes the item's list membership unknown: the item is neither part of a proven population nor an independent read (Snellius §6.4.2 would otherwise count it as an independent observation).

**Which reads.** Resources (`collectKind`), workloads (Deployments, Pods, Services, EndpointSlices, Events), the Namespaces list in all-namespace mode (`projection`), GatewayClasses in the install collector, and the CRD list (`projection`). The proxy replica inventory keeps its own contract (`Manifest.ProxyInventory`, D-040) and gets no list outcome. A GET is an independent read: a read window, no outcome. Each item holding listed objects names its list in `Item.List`, and so does the error record a failed or denied LIST writes (`resources.go:228`, `install.go:90`). Two reads of the same kind and domain (GatewayClasses in resources and in install) are told apart by that link. Fallback is available only through an error record whose `list` names a valid outcome that allows it; a missing or cut link allows none. A workload file that holds one namespace of an `all-namespaces` list names that list.

**Writer seam.** An internal interface the writer's sink implements; built-in collectors reach it by type assertion. `pkg/bundle` does not change, so downstream collectors can neither claim a list nor a read window, and their items stay unknown for both *(our call, r2)*.

### 14.4 Field 2: read windows
`Item.Observed {start, end}` on kgwctl's clock (the clock of `Window.Start` and `capturedAt`), UTC, `start ≤ end`:
- `start` is when the request was sent; `end` is when the last byte of the response body was read, before any identity re-check or staging. A failed or cut body records the window, and the item is unusable as today.
- An item from a LIST omits `observed` and uses its list's window. An item with both a list and its own window is invalid.
- GETs, logs, metrics scrapes, config dumps and stats carry their own window. Computed items (the check report, `version.json`) have none.
- kgwbundle's `ReadWindow(path)` answers only for the committed usable record of that path, from its own window or a valid outcome of its list; otherwise unknown. `capturedAt` is never a read time.

kgwctl records windows, not tolerances; Snellius maps them to a join tolerance (Snellius §7.3).

### 14.5 Field 3: label provenance as a writer guarantee
Snellius needs to know that the labels a join reads (Namespace labels for selector scope, `kubernetes.io/service-name` on EndpointSlices) are the API server's values. Instead of a per-file locator, the writer guarantees, for `metadata.labels` values of objects in the archive *(our call)*:
1. **Marked rewrites.** Every rule that can rewrite a `metadata.labels` value (key-name, header-pair and pattern rules) leaves the marker `[redacted]` (`internal/redact/redact.go:15`) in it. The JWKS projection rewrites without a marker, but cannot reach a label value; the guarantee is scoped to labels for that reason.
2. **Keys stay.** Redaction never removes or renames a label key. The only removals are `metadata.managedFields` and the last-applied annotation (`walk.go:190-193`).

`[` and `]` are not valid in a label value, so a label value with the marker was rewritten and any other is exactly the API server's. The manifest carries `labels-marked`; kgwbundle exports `LabelRewritten(value string) bool`.

**Discovery selectors** (the install's `Scope.Discovery`, used for assignment) are rendered into the manifest, pattern-redacted and then truncated without a count (`manifest.go:327`). A truncated selector can read as a different valid one, and an omitted alternative of an OR list can change which namespaces match. The wire field stays `[]string` (v0.2.1 would reject objects there, kgwbundle `manifest.go:169`). The discovery scope gains `selectorsClipped` (selectors shortened), next to the existing `selectorsOmitted`. A discovery scope is usable for assignment only as a whole: no selector omitted, none clipped, none holding the marker, and every alternative parses. The writer renders selectors with `metav1.FormatLabelSelector` (`pkg/bundle/bundle.go:274`), which writes an empty selector, a match-all, as `"<none>"`. The reader reads `"<none>"` as match-all; Task 16 first checks that the writer never records a nil selector as an alternative (which would render the same way), and a `"<error>"` alternative makes the scope unusable. A fixture with `[{}]` on a competing install covers it.

**Booleans keep their type.** The key-name rule (`rules.go:41`, any key ending in `token`) turns `automountServiceAccountToken: false` into the string `"[redacted]"` (`walk.go:133`), so the Pod, Deployment or ServiceAccount no longer decodes. r2 rule: a boolean under a credential-named key keeps its value, since one bit holds no credential. Numbers stay masked (a numeric `spec.password` is masked today, `review_test.go:179`) and header-pair values stay masked whatever their type (O7).

**Known typed fields keep their value (O7a, owner 2026-12-12).** Below a credential-named key the key-name rule also masks typed values that hold no secret, and Snellius then rejects the object (typed round trip, Snellius `pkg/offline/assemble.go:238`): `expirationSeconds` in every projected `serviceAccountToken` volume, and a resource quantity whose resource name matches the rule (for example `example.com/license-token: "1"`). A short, reviewed list of rules keyed by kind and field path keeps these values: in Pods and Deployment Pod templates, `serviceAccountToken.expirationSeconds`, Secret-volume `defaultMode` and `items[].mode`, projected Secret-source `items[].mode`, and every `resource.Quantity` value of the Pod (spec and status) and of the Deployment's Pod template, as a field or as a map or list element: `resources.requests` and `resources.limits` of the Pod and each container, `overhead`, ephemeral volume claim `resources`, the container statuses' `allocatedResources` and `resources`, `nodeAllocatableResourceClaimStatuses[].resources`, `emptyDir.sizeLimit` and `resourceFieldRef.divisor`. The quantity paths are derived from the k8s.io/api types with reflection, matching the Go type rather than a named type such as `ResourceList`, so a field that a hand-written list misses (Codex rounds 7 and 8) or that a k8s.io/api bump adds is covered. A quantity stays only as a number or a string that parses as one. Everything else keeps today's rules; a general "numbers keep their value" rule is rejected because it would keep a numeric credential below a credential-named object (`apiToken: {value: 12345678}`). The writer fidelity test checks the archive directly: planted secrets are gone, the listed values survive, and every archived Pod, Deployment, Service and EndpointSlice passes Snellius's typed check. Selector values with credential-like label keys are a later item (they touch the label guarantee of field 3).

### 14.6 Field 4: install completeness
`Scope.Detection {status, reason, rejected}` and `Scope.Found []FoundInstall` with `FoundOmitted`.
- `Found` lists every install detection resolved, with `selected` for those in `Scope.Installs` (today only the selected install is recorded, `bundle_scope.go:71`).
- **Facts, not a stability verdict** *(r9)*. Rounds 4–8 tried to let kgwctl decide when an install's scope is stable enough to rule out a competitor; every rule opened a deeper case (rollouts, terminating Pods, informer coverage, per-Pod admission, redacted selector labels). Whether a recorded scope proves assignment is an offline decision, which Snellius owns (its §7.3, with a design note and review per promotion). kgwctl therefore records what detection saw and makes no claim that it holds outside `Detection.observed`. Per entry, as detection saw them: namespace, Deployment name, UID, `metadata.generation` and `status.observedGeneration`, Pod selector (`spec.selector`), the controller names its detector claims, the resolved discovery scope with its source: `pod` (by name and UID), `template`, `assumed`, or `provider` (a registered scope provider, by name), so the bundle never attributes a scope to a read that did not happen, and every Pod the loader held for that Deployment (name, UID, `pod-template-hash`, Ready, terminating). It also records every Pod watch selector that fed detection (one per registered detector, `pkg/setup/setup.go:175`; the loader merges their stores, `pkg/cache/cache.go:686`, so coverage is their OR), so a consumer can tell when a Deployment's Pods were outside all of them. Labels in these facts follow the label guarantee (§14.5).
- `Detection.observed {start, end}`: from the loader's start to detection settling. Every fact in `Found` was read inside it (the loader reads through informers, so there is no per-object read time).
- `status: complete` when every detector input the loader configures (`load.go:141`) reports a synced, readable state in `load.Result.Inputs`, and detection settled. Otherwise `incomplete`, with `reason` `loading`, `denied` or `failed`. `Detection.rejected` counts candidates detection rejected though their reads succeeded. Snellius exposes rejections only as error strings (`pkg/engine/engine.go:350`), so kgwctl records no reasons and gives them no meaning *(r4, simpler)*.
- **Necessary, not sufficient.** kgwbundle states the conditions without which no consumer may rule out a competitor: `Detection.status` is `complete`, `Found` is present, `FoundOmitted` is 0, and `rejected` is 0 (a rejected candidate might be a competitor). A surviving `complete` with a cut or dropped `Found` rules out nothing. Whether the facts then suffice is the consumer's rule.
- Detection runs cluster-wide from the loader's configuration, so `-n` does not make it incomplete. Task 18 checks this with a test first *(inferred)*.

### 14.7 Fields 5 and 6: comparison data and typed recorded findings
- **Field 5.** `view.CheckFinding` (`internal/view/check.go:69`) gains `compare: {key, reason}`, copied from `health.Finding.Compare` (Snellius `v0.10.0`, untagged there). It appears in `check/check.json` and in `kgwctl check -o json|yaml`, additively; goldens and the Check shape test (`bundleview/checkshape.go:62`) change. It needs Snellius `v0.10.0`, so its task waits on that tag.
- **Field 6.** `kgwbundle.DecodeCheckFindings(b) ([]RecordedFinding, Evidence, Reason)`: install, ID, code, severity, resource ref, and the comparison key and reason when present. The Check report validation `bundle analyze` uses today (`internal/bundleview/recorded.go:105`, `checkshape.go`) moves into kgwbundle, so both readers accept and refuse the same reports. kgwbundle imports nothing from Snellius.
- **Redacted keys.** The report passes through the pattern pass (`bundle_check.go:72`). `RecordedFinding.CompareState` is `present`, `absent` (a legacy report) or `unusable` (a key or reason holds the marker, or does not parse). Unusable must not take Snellius's legacy fallback: at `3c40b17`, an empty key on 005 or controller 021 is rebuilt from install, code and resource and can clear (`pkg/offline/result.go:174`). The 4c.4 adapter therefore passes an unusable entry with a key that matches no assessed key, which Snellius classifies `undecided-offline`; the 4c.4 plan names this mapping. kgwctl asks Snellius to add an explicit state to `offline.Recorded` later.
- **Lenient `compare`.** A bad `compare` never invalidates the report or the finding: `compare: null`, a `compare` without `key`, or a key or reason of the wrong type gives `CompareState: unusable`, and the finding stays a valid recorded finding. So a capture whose only warning carries a bad `compare` keeps its warning and its verdict.

### 14.8 Numbers: the contract, and no reader change in `v0.3.0`
r2 and r3 proposed a stricter number decode in kgwbundle. Round 3 showed it cannot hold end to end: client-go decodes the API response, `redact.Object` round-trips the object through JSON (`internal/redact/object.go:27`), so a CRD's `1.0` is already `int64(1)` in the archive, and Snellius's read-back marshals to JSON again (`frombundle.go:1099`). r4 therefore states the contract and leaves the decoders as they are *(our call, r4)*:
- A bundle holds each object as a JSON round trip of client-go's decoding: integers within int64 are exact; decimals are `float64`; a decimal with an integral value may come back as an integer. A live read through client-go and the same JSON round trip gives the same values, so offline matches live.
- The case Snellius raised (`observedGeneration: 1.0000000000000001` reading as `1`) needs a hand-made archive. Offline analysis trusts a bundle written by a supported kgwctl and not changed afterwards (Snellius D-161, amending D-159), and no kgwctl path writes such a value. No format-1 writer produces it, because the API server validates integer fields.
- kgwbundle's decoders keep their `v0.2.1` behaviour, so no caller changes. Exact-number decoding is deferred; it needs the writer to keep the API server's raw bytes, which is a larger change than this sub-phase.

### 14.9 Writer fidelity
An end-to-end test over the object fixtures (Snellius ask 1), from the raw API JSON response through client-go decoding, redaction and the archive: the member, decoded, equals the redactor's output; and that output, compared with the API object after the same JSON round trip (§14.8), differs only at values a rule rewrote (strings that now hold the marker, masked numbers, JWKS projections) or at the two documented removals; no label key changes; and no boolean changes outside a sensitive header pair, whose value stays masked whatever its type (§14.5).

### 14.10 Testing
- kgwbundle: decode and validate each new field and guarantee; hostile fixtures for a list ID no outcome has, a malformed `Item.List` (membership unknown, not an independent read), `written + Σ excluded > listed`, a duplicate ID, `complete` with an exclusion, a `complete` outcome with `pages`, `listed`, `written` or `observed` missing or `null`, `end < start`, an item with both a list and its own window, cut `Lists` and `Found`, `Detection: complete` with `FoundOmitted > 0` and with `Found` dropped (competitors not ruled out), a placeholder manifest, a malformed new field (that fact unknown, manifest readable), a list whose committed members are fewer than `members`.
- Writer-produced conformance fixtures, with reader expectations: an empty successful list (`complete`, `listed: 0`); a non-empty, unbounded route list whose `Keep` excluded nothing (`complete`, qualifies for KGWUI-004); `Keep` exclusions in two namespaces of an `all-namespaces` list; the same workload name in two namespaces, once whole and once with one partition dropped at placement; a non-empty Namespace projection and CRD projection; Events (`filtered`, `since`); a denied list; through the real HTTP client: a deadline before any body byte (`bodyReceived: false`), a 200 that sends part of the first page and then times out (`bodyReceived: true`, no fallback), a 403 on the first page, and an `undecodable` first page; a failure after one page; seal before the request, during the first page, after page 1 with a continuation token, during a later page, and after the answer but before the sink write; a member dropped at placement; a cut item record (status `complete`, reader says not proven); an empty resource list with no member next to an empty per-namespace workload file dropped at placement, and one whose sink call lost the race with seal (both `incomplete`); a LIST endpoint answering 200 with a single object, with `items` missing, with `items: null`, and with `items: []` plus a non-string `metadata.continue` (each `undecodable`, no fallback); a CRD with a custom `listKind`, a page with objects (accepted, proven) and an empty page (accepted, not proven); an empty built-in list (proven); an empty Gateway API CRD list with its conventional `HTTPRouteList` (not proven); a built-in identity with the wrong domain, such as `pods` as `cluster` (not proven); a page with a valid `items` array but the wrong `apiVersion`, and a single custom resource carrying `items: []` (both `undecodable`); a non-empty page whose items name another kind (refused before normalization); GatewayClasses listed by both collectors where one fails with no body and the other loses a partial body (fallback only through the first one's linked error record); two installs with `--install`, with disjoint scopes, overlapping scopes with different controller names, and overlapping scopes with the same names (facts recorded for both); a rejected candidate and an unavailable detector input (necessary conditions fail); a clipped selector and an omitted OR alternative that was the only match; a match-all selector (`[{}]`) on a competing install; a controller Deployment mid-rollout at detection (old and new Pods with their hashes, Ready and terminating states recorded as seen); a Deployment whose Pods fall outside every watch selector (no Pods recorded, the selectors show why); a Pod outside its own detector's watch but inside another's (recorded, with both selectors); a scope from a registered provider (source `provider`); a Namespace label rewritten by the key-name rule; a Deployment and a ServiceAccount with `automountServiceAccountToken: false`; a numeric `spec.password` and a boolean in a sensitive header pair, both still masked; a check report with `compare`, one whose key the pattern pass rewrote, one with `compare: null`, one without a key, one with a wrong-typed key (each `unusable`, the finding and verdict kept), a `v0.2.x` report and a format-0 report; a writer capture with a real recorded KGWUI-005 whose exact key and reason survive; a metrics scrape with a delayed body; two reads whose windows do not overlap although their collectors ran together.
- A downstream fixture: a downstream collector that writes objects stays without list and window, and Snellius's unknown-collector rejection still holds although every built-in list is complete.
- A contract fixture for Snellius's first promotions: a KGWUI-024 positive case with the GatewayClass, the unique install assignment evidence (complete detection, usable scope and claims), a Gateway with a non-zero `creationTimestamp` no later than the sample's read window, a controller metrics sample with its window and usable Pod attribution; and a control without the series, whose Snellius expectation is undecided. kgwctl asserts only the facts; Snellius owns the decision.
- kgwctl: manifest bytes old writer against new are equal apart from the added fields (§8); existing `bundle analyze` verdicts and exit codes unchanged.

### 14.11 Release and order
- kgwbundle `v0.3.0` at the 4c.5 close, through the release gate (AGENTS §23); kgwctl pins it; E16 update; a `cross-repo` notice to Snellius after the tag.
- Fields 1–4, 6 and §14.9 do not need the Snellius tag; field 5 lands after Snellius `v0.10.0`, in the same sub-phase.
- kgwctl first writes these fields in its next minor, together with 4c.4 (O8).

### 14.12 Owner decisions
All decided by the owner on 2026-12-10.
- **O6.** 4c.5 is its own sub-phase; 4c.4 keeps its number.
- **O7.** Booleans under credential-named keys keep their value; numbers and header-pair values stay masked. No `v0.2.x` patch: the fix ships in the next kgwctl minor.
- **O8.** Field 3 ships in kgwbundle `v0.3.0` as the scoped marker guarantee. kgwctl writes the fields in its next minor, together with 4c.4.
- **Round 13.** The EndpointSlice-from-a-CRD finding is rejected: no kgwctl code path or real capture produces it (Snellius D-161). Review findings about bundle input count only when a supported kgwctl can write that input.
- **Numbers.** Exact-number decoding stays deferred (§14.8).

## 15. Offline recompute on Snellius `v0.10.0` (sub-phase 4c.4)

r8, 2026-12-10, author Claude (Opus 5.5). Status: **approved by the owner 2026-12-14 (D-043, O9–O13).** r2 takes the round-1 Codex review ([`reviews/4c.4-design-codex.md`](reviews/4c.4-design-codex.md)), r3 round 2 ([`-r2`](reviews/4c.4-design-codex-r2.md)), r4 round 3 ([`-r3`](reviews/4c.4-design-codex-r3.md)), r5 round 4 ([`-r4`](reviews/4c.4-design-codex-r4.md)), r6 round 5 ([`-r5`](reviews/4c.4-design-codex-r5.md)), r7 round 6 ([`-r6`](reviews/4c.4-design-codex-r6.md)), r8 round 7 ([`-r7`](reviews/4c.4-design-codex-r7.md)). Sources: D-041, §7, §14.7, Snellius bundle-library design §5–§8 and §11 (approved r8, with D-158, D-160 and D-161), and the exported API of Snellius `v0.10.0` read from the module (`pkg/offline`, `pkg/offline/frombundle`). `file:line` references into Snellius are at the `v0.10.0` tag; references into kgwctl are at `1bf75ac`. Items marked *(our call)* are the author's choices.

### 15.1 Scope
4c.4 adds the offline framework to `bundle analyze` (D-041): one offline run per bundle, recomputed findings kept apart from recorded ones, the four difference classes, and offline coverage. On `v0.10.0` only two branches decide offline: KGWUI-005 (controller not ready) and the controller case of KGWUI-021 (rollout stuck). Every other branch reads "could not check" (Snellius D-157; the decide functions are the only two in the matrix, `pkg/health/offline.go:86` and `:100`).

Anti-goals: no finding logic in kgwctl; no change to kgwbundle or to what a recorded report means; no writer change in 4c.4; no new flag; recorded and recomputed findings never in one list.

**Prerequisite (writer, 4c.5).** Redaction masks a number under a credential-named key, so a projected `serviceAccountToken` volume's `expirationSeconds` becomes a string. That Pod or Deployment then fails Snellius's typed round trip (`pkg/offline/assemble.go:238`), and a rejected controller Deployment blocks both branches (`assemble.go:420`). The 4c.5 fix (O7a, owner 2026-12-12, §14.5: a reviewed list of typed Pod and Deployment fields keeps its value, `expirationSeconds` among them; other numbers stay masked) gates the live acceptance (Task 25) and the release. Adapter work and envtest cases without a projected token can go ahead before it. Archives written before the fix can still show offline gaps for this reason.

**Prerequisite (writer, 4c.5): the producing build** *(proposed, pending the owner, O14)*. A recorded finding may clear offline only when the stock kgwctl build wrote the report: a downstream build can record findings from its own detectors, checks or process source, which the stock offline run (§15.2a) does not reproduce. Today the check report's `producer` records only the kgwctl version string, which a downstream build sets freely, and the Snellius version (kgwbundle `cluster.go:84-90`, kgwctl `internal/app/bundle_check.go:72`). So 4c.5 adds, additively and before the kgwbundle `v0.3.0` tag, two fields to `producer` and one to each recorded install:
- `module`: `debug.BuildInfo.Main.Path` of the binary that wrote the report (a downstream main in its own module cannot set it to kgwctl's path; a main inside kgwctl's module, such as `examples/downstream`, records kgwctl's path, so `module` is never enough on its own);
- `registry`: `stock`, or `custom` when the build passed a non-nil registry to `cli.WithRegistry` (`pkg/cli/cli.go:40`);
- per install, `uid`: the UID of the controller Deployment the live check resolved for that install.

The UID is needed because the recorded report names its subject only by reference: `objects.Ref` has group, kind, namespace and name and no UID (Snellius `pkg/objects/objects.go:18-23`), the comparison key is built from that reference (`pkg/health/checks.go:222`), and the 005 finding carries no facts (`checks.go:249`). So a same-name Deployment that replaced the recorded one has the same key.

kgwbundle decodes all three leniently: a missing or malformed value is `unknown` and never invalidates the report or changes its verdict.

### 15.2 How `bundle analyze` calls Snellius
After `kgwbundle.Read` and the 4c.3 view, on the same `*kgwbundle.Bundle`:
1. **Input.** `frombundle.Input(b)` (`frombundle/frombundle.go:63`). It never refuses a readable bundle; it errors only on a nil bundle. It sets `Start` and `End` from the manifest and reads the scope, discovery, `resources/`, `workloads/`, `install/` and the proxy inventory (`frombundle.go:59-62`). It reads the kgwbundle `v0.2.1` fields only, so the 4c.5 fields change no offline outcome on `v0.10.0` (D-158).
2. **Run.** `offline.Run(ctx, in, offline.Options{})` (`offline.go:183`): no `Registry`, so Snellius uses the stock registry, `extension.New()` (`offline.go:197-200`), never the registry of the CLI that embeds kgwctl (§15.2a). `Pinned` stays empty: every install runs. `Now` is the capture end: `Run` sets a fixed clock at `in.End` (`offline.go:212`, `clock.go:11`), and a fresh engine computes once (`offline.go:191`). kgwctl does not call `Run` when the manifest records no capture end; that is the `run` gap *(our call)*, so the clock is never the zero time.
3. **Recorded findings.** The 4c.3 view already decodes the report with `kgwbundle.DecodeCheck` (`internal/bundleview/recorded.go:100`). The adapter flattens that result's installs into `[]offline.Recorded` (`result.go:57`), so the recorded view and the comparison read one validation and one bounded decode. `CompareState` is per finding, since a current report can also lack `compare` on one finding (§14.7):
   - `present`: `Key` and `Reason` as recorded;
   - `absent`: both empty, so Snellius matches 005 and controller 021 on install, code and resource (`result.go:187-205`);
   - `unusable`: `Key` is a fixed kgwctl token that is not a comparison key. `keyOf` cannot parse it and returns `""` (`result.go:192-196`), so the entry is `undecided-offline` (`result.go:162`) and never takes the legacy match.
4. **Compare.** `offline.Compare(recorded, r)` (`result.go:134`), only when the recorded report is usable (R8, R9). A usable report with no findings is compared, so every decided finding is `new-offline`. Without a usable report kgwctl shows the recomputed findings and skips the comparison *(our call)*.
   **Clearance rule** *(our call)*: kgwctl keeps a `cleared-offline` only when both hold, else it shows that difference as `undecided-offline` with a `reason`:
   - the report's producer has `module` `github.com/DuncanDoyle/kgwctl` and `registry: stock` (`reason: producer not stock` otherwise, every format-0 and `v0.2.x` report included);
   - the recorded install's `uid` equals the UID of the controller Deployment the offline run assessed (`reason: subject not the same object` when they differ, `reason: subject UID not recorded` when the report has none). The assessed UID is the UID of the archived controller copy `install/<namespace>/<deployment>.yaml`: Snellius decides 005 and the controller 021 only for an unconflicted Deployment, whose copies agree on UID and `resourceVersion` (Snellius design §5.4, §6.2), so that copy is the one assessed.
   - Known limit *(our call, r8)*: without that member (`--skip install`, or a failed install GET) there is no assessed UID, so a valid clearance shows as `undecided-offline` with `reason: subject UID not recorded`. This errs toward undecided, never toward a false clearance.

   The other classes stay as Snellius gives them.
5. **Versions.** `Result.Snellius` is `offline.Version()` (`version.go:15`): the Snellius dependency's version in a release build. The header already shows the recorded report's producer; kgwctl shows both and claims no parity between different Snellius versions.

Snellius `v0.10.0` requires kgwbundle `v0.2.1`; kgwctl requires `v0.3.0`, which the build selects. The call chain was compiled and run against the `v0.10.0` tag and the local kgwbundle on every conformance fixture.

**Failure is a gap, never a crash.** An error from `frombundle.Input` or `offline.Run`, or a panic in either, is recovered and becomes the `run` gap with its reason *(our call: recover, because the archive is untrusted input)*. The command still prints one readable envelope; the 4c.3 sections are unchanged. The runner is a per-call option of `bundleview.New` (nil means `offline.Run`), so tests inject a failing runner per invocation, in `bundleview` and through Cobra via the `app` test hooks (`internal/app/export_test.go`), and both reach the same recovery code.

### 15.2a The offline boundary: the stock registry only
The offline run always uses the stock registry: Snellius's built-ins and the kgateway pack, as `extension.New()` builds them *(our call)*. The registry of a downstream build is never passed, so no downstream callback reaches the offline run: no detector, check, process source, proxy stats source, scope provider, verifier or authorizer. Snellius `v0.10.0` calls an install's process source before its offline guards decide (`pkg/engine/engine.go:470`, `:566`), and a downstream hook may read a live cluster; §7 requires archive-only input.
- The stock controller 021 keeps `process.Kube`, which reads the snapshot only (`pkg/process/kube.go:19-26`), so it decides as on `writer/clean`.
- An install that only a downstream detector finds is not detected offline. The §15.3 count turns that into a `selection` gap, never a clean result, in line with O9. Offline recompute in a downstream build therefore covers only stock kgateway installs (O13).
- A downstream build that wants offline checks later needs an archive-only pack contract in Snellius; that is out of scope (§15.9).

### 15.3 Selected installs
The manifest names the selected installs by namespace and Deployment. On `v0.10.0` an install decides offline only when `Input.Installs` names it (Snellius design §6.2 rule 1), so a detected competitor the capture did not select never decides. Coverage therefore counts *(our call)*: the result must hold at least as many installs with both evaluated branches `decided` as the manifest has selected installs. Fewer is a coverage gap (§15.6 rule 2). With at least one selected install, zero result installs, or two selected installs with one decided result, are always gaps. A bundle with no selected install is already incomplete in 4c.3: the writer skips the install items and the `controller-metrics` collector, or records a detection input that is not ok. A result install that reads "could not check", such as a competitor, is shown without a gap of its own (Snellius notes it, `result.go:123-125`).

**Selection is shown as the capture-time fact, not on result installs.** `InstallResult.Install` is the engine's install ID (`result.go:37-39`), and nothing in the result says which Deployment it is. So kgwctl never labels a result install selected or not. `recomputed.selection` shows the manifest's selected installs as captured (namespace, Deployment, how they were chosen, and the `Scope.Found` ID on a bundle with the `install-detection` guarantee), and once, for the whole selection, the reason kgwbundle's `InstallDetection` gives when the detection facts are not usable (for example `ReasonFoundAmbiguous`, `metadata.go:451`). Coverage never reads it.

This matters because Snellius can drop an install entirely: a `v0.2.x` writer redacts `expirationSeconds` in the controller Deployment's projected-token template to a string, Snellius rejects both Deployment copies during `Run` (`pkg/offline/evidence.go:82`), and the result can hold zero installs while the 4c.3 view still accepts the object as YAML (`internal/bundleview/coverage.go:453`).

### 15.4 What 4c.4 evaluates
The **evaluated offline branches** are `controller pods/not-ready` (005) and `stuck rollouts/controller` (021), named in kgwctl at the bundle boundary *(our call)*. A branch that can never decide in this release and one that a bundle blocked are both "could not check"; only `BranchOutcome.Reason` (`result.go:46-54`) tells them apart, and its values are unexported text for people (`pkg/health/offline.go:51-59`), not a contract. A test pins the set: on `writer/clean` the decided branches are exactly these two.

The list is reviewed on each Snellius bump, with a fixture that exercises every newly promoted branch; the clean fixture alone may lack the evidence a promotion needs. Phase 5 reuses the plain `offline.Input` boundary; overlays need Snellius's own API work (Snellius design §10).

Nothing reads "corroborated, not established" on `v0.10.0`: that state returns with KGWUI-023 (Snellius design §8.2).

### 15.5 Output
`BundleAnalysis` gains two fields, additively within `kgwctl.kgateway.dev/v1alpha2` (docs/output.md, Stability):

| Field | Content |
|---|---|
| `recomputed` | Always present. `ran`; `error` when it did not run; `snellius` (version); `now` (the capture end); `convergence` (`unknown`); `evaluated` (the §15.4 branches); `installs[]` with `install`, `state` (never `healthy`), `findings[]` and `branches[]` (`check`, `branch`, `codes`, `state`: `decided` or `could-not-check`, `reason`); `selection` (the selected installs as captured, with their `Found` ID, and one `InstallDetection` reason for the whole selection when its facts are not usable, §15.3; the number of decided result installs; the shortfall; omitted when the run did not run); `coverage[]` (Snellius's notes, `input` and `reason`, run-generated ones included); `adapterRejections[]` (`source`, `reason`: `offline.Input.Rejections`); `compared` |
| `differences` | Omitted when the comparison is skipped; `[]` when it runs and nothing differs. Each: `class` (`changed`, `cleared-offline`, `undecided-offline`, `new-offline`, Snellius's tokens, `result.go:69-78`), `reason` (`producer not stock`, `subject not the same object` or `subject UID not recorded` when kgwctl shows a cleared finding as `undecided-offline`, §15.2 step 4), `key`, `recorded` (`install`, `id`, `code`, `severity`, `resource`, `compareState`) and `recomputed` (a finding) |

- A recomputed finding has `id`, `code`, `slug`, `severity`, `install`, `resource`, `message`, `detail`, `evidence` and `compare {key, reason}`. `evidence` is the typed facts through the same JSON projection `check` uses (`internal/view/check.go:79`, `:345-350`), shown whenever Snellius returns facts (D-041: facts are shown). A 021's Pod and waiting reason are conditional: Snellius attaches them only from a controller process with a waiting reason (`pkg/health/process.go:438`), and on `v0.10.0` that needs a complete cluster-wide Pod list (`pkg/offline/assemble.go:534`), which a bundle's per-namespace partitions do not give (`frombundle/frombundle.go:298`). It has no next steps: `check`'s steps are commands against a cluster.
- "changed" compares severity and the reason token only (D-041); Snellius implements it (`result.go:165-171`). Facts that differ alone are no difference. A legacy match with the same severity is `undecided-offline`, because its reason cannot be compared.
- An `unusable` recorded finding cannot claim its recomputed twin, so a run that decides the same finding shows it twice: `undecided-offline` for the recorded entry, `new-offline` for the recomputed one, with `compareState` beside it, until Snellius adds an explicit state to `offline.Recorded` (§14.7).
- `notEvaluated` keeps its documented meaning. `offline-checks` stays listed when the offline run did not run. When it ran, `offline-checks` is replaced by `offline-branches-unsupported`: the branches outside `recomputed.evaluated`. Removing a value from the list changes no field's meaning.
- **Text.** After Proxies, two sections: "Findings recomputed offline" (Snellius version and `now`; per install the state, the evaluated branches and their outcome, the findings with their evidence, and a count of the other branches that could not check; the selection state; Snellius's notes grouped by reason with counts; the adapter-rejection count) and "Differences" (one line per difference: class, code, resource, both severities, and `compareState` when not `present`). The closing summary counts recomputed warning and error findings next to recorded and listener ones. Text from the bundle goes through `print.Clean`.

### 15.6 Exit codes
§3.3's precedence stays. Two rows gain one clause each *(our call)*:
- Row 2 (exit 1) also counts **a recomputed finding of severity warning or error**, in any install of the result.
- Row 3 (exit 2) also counts the **offline gaps** (gap kind `offline`). Each sets `coverage.verdict` to `incomplete`:
  1. `run`: the run did not produce a result (no capture end, an error or a panic);
  2. `selection`, with the shortfall as count: fewer result installs decided both evaluated branches (§15.4) than the manifest selected (§15.3). The gap lists the "could not check" reasons Snellius gave on the evaluated branches, so the cause is visible;
  3. `adapter-rejections`, with a count: `offline.Input.Rejections` (`offline.go:51-53`) is not empty. Rejections that `Run` makes while it screens and assembles reach kgwctl only as `Result.Coverage` notes (`pkg/offline/evidence.go:85`, `assemble.go:85`); they are shown, not gaps. When they block an evaluated branch, rule 2 counts it.

**This supersedes D-041's "every check that reads could not check is a gap"** for the branches `v0.10.0` cannot decide: they are shown (`branches[]`, `offline-branches-unsupported`), not gaps. So a clean capture exits 0 with those branches visible; a test pins it. Only the evaluated branches count.

A recorded finding stays counted when the offline run clears it: `cleared-offline` and `undecided-offline` change no recorded count *(our call)*.

**Rule for existing bundles.** First match wins, so against the 4c.3 exit code: 1 stays 1; 2 can become 1 when the run finds a warning or error, with coverage still incomplete; 0 can become 1 (a recomputed finding) or 2 (an offline gap). Nothing becomes 0. On today's conformance corpus one fixture changes: `writer/downstream-collector` goes from 0 to 2, because Snellius does not identify the controller when the manifest records a collector it does not know (`frombundle/frombundle.go:585`, Snellius design §6.4.3). Every other fixture with an adapter rejection is already incomplete in 4c.3; `writer/downstream-collector` was complete and also gains an `adapter-rejections` gap (its unknown collector and an unserved Widget version), as D-043 and O9 expect. A test asserts this per fixture.

### 15.7 Bundle versions
| Bundle | Offline run | Recorded findings |
|---|---|---|
| format 0 (kgwctl `v0.1.x`) | runs; the inputs format 0 lacks become Snellius notes (`frombundle.go:83-85`) and keep their `missing-input` gaps; 005 and 021 read "could not check" (no member limit, Snellius §6.4.3), so the offline branch never clears a recorded finding | no `compare`: `absent` |
| format 1 from `v0.2.x` | runs and decides without the 4c.5 facts, since Snellius reads only `v0.2.1` fields | `absent`: legacy match for 005 and controller 021; same severity gives `undecided-offline`; a cleared finding also reads `undecided-offline`, because the report has no producer `module` or `registry` (§15.2 step 4) |
| format 1 from the next minor (kgwbundle `v0.3.0`) | runs | per finding `present`, `absent` or `unusable` |

### 15.8 Bounds
- The offline run reads the archive already in memory, bounded by `--max-size` and §4.4. It decodes the object members again, under kgwbundle's limits; it does not read logs, stats or config dumps (`frombundle.go:59-62`). One engine run, no retry, no network call.
- Measured on the writer fixtures: 1–12 MiB allocated and under 20 ms per offline run.
- **Budget** *(our call)*: the whole `bundle analyze` path, read through output, peaks under 512 MiB of heap on a writer-shaped capture of 5 000 HTTPRoutes, 5 000 Services and 5 000 EndpointSlices that reaches snapshot assembly. Task 25 measures it end to end and records the number; a run over budget goes back to the owner before release. kgwctl adds no cap of its own.
- Snellius's notes and adapter rejections grow with the manifest's records (3 623 notes for `writer/bounded-manifest`). JSON lists them all; text groups them.

### 15.9 Out of scope
KGWUI-004, 023, 024, the proxy case of 021, version skew (022) and parity with Snellius bundle mode move to a later sub-phase that follows Snellius's promotion minors (D-041). Also out: "corroborated, not established", overlays (Snellius design §10), a typed Snellius rejection or selection API and an archive-only pack contract for downstream builds (later asks), a recompute opt-out flag, and any change to kgwbundle or the writer in 4c.4.

### 15.10 Testing
- **Acceptance (writer-produced fixtures):**
  - 005 cleared offline: one collector worker and a test-only hook before `check`; the hook updates the controller Deployment's `/status` to not Ready (same object, same UID). Assert the archived copies (`install/`, `workloads/`) agree on `resourceVersion` and UID and show Ready, the recorded report holds KGWUI-005 with `compare` `present` and the install's `uid` equal to that UID, and the command reports `cleared-offline` with exit 1.
  - 005 same-name replacement: the hook instead deletes the controller Deployment and creates one with the same name, not Ready (a new UID). The recorded 005 has the same key, but its install `uid` differs from the archived copy's → `undecided-offline`, `reason: subject not the same object`, never `cleared-offline`; exit 1.
  - 005 the same: `writer/check-compare` → no difference for 005; exit 1.
  - Controller 021: `ProgressDeadlineExceeded`, one ready replica, current status → 021 decided, the exact key and reason, no difference. The evidence projection is tested on its own with a recomputed finding that carries facts. A stale-status variant: the live check still records 021 (the extractor gives the deadline reason priority over generation lag, `pkg/process/kube.go:116`); offline both branches could not check (`pkg/health/offline.go:125`) → offline gaps beside exit 1.
  - A clean capture: exit 0, the unsupported branches visible as `could-not-check`.
- **Comparison classes:** a valid report with no findings beside a decided 005 → `new-offline`; the same severity with another reason token → `changed`; different facts alone → no difference; `differences` omitted when the comparison is skipped and `[]` when it runs with none (JSON and YAML).
- **Compare states through the production adapter** (hand-edited copies only test the mapping, D-161): `unusable` (a rewritten key, `compare: null`, no key, a wrong-typed key) → `undecided-offline`, plus `new-offline` for a decided twin; `absent` on one finding of a current report. Legacy: a capture by released kgwctl `v0.2.0` with the controller scaled to 0 → recorded 005 `absent`, `undecided-offline`; a hand-edited `writer/clean` with a legacy 005 and no producer fields → `undecided-offline` with `reason: producer not stock`, never `cleared-offline`; `writer/v0.2.x` decides without the 4c.5 facts; a capture by released kgwctl `v0.1.1` (format 0) with the controller scaled to 0, so its report holds a real 005, keeps its `missing-input` gaps and never clears that finding. The released binaries capture on kind `kgwctl-live`; each archive is checked in with its producing version.
- **Producer and subject (§15.2 step 4):** a writer-produced capture by a downstream build with the stock detector and a custom process source, whose report records the controller 021 that the stock run then decides clean → `undecided-offline`, `reason: producer not stock`, never `cleared-offline`; a stock report with `registry: custom` or `module` missing → the same; a stock report without the install `uid` → `reason: subject UID not recorded`; the `writer/check-005-cleared` stock capture → `cleared-offline`.
- **Selection (§15.3):** a capture pinned to one of two stock installs (the pinned controller decides both branches, the other shows "could not check" for both, no gap, exit unchanged); zero result installs and two selections with one decided result (gaps, never exit 0, on hand-made input); a `v0.2.0` capture whose controller Deployment template has a projected-token volume, so Snellius rejects the Deployment and returns no install → the rule-2 gap, never exit 0.
- **Stock registry (§15.2a), through Cobra:** a stock build on `writer/clean` → exit 0, the controller 021 `decided`; a downstream build that registers a detector, a check and a process source that record calls, on a capture whose install only that detector finds → none of them is called, and the install reads as a `selection` gap.
- **Failure at the CLI:** a run error, a panic and a manifest without a capture end, injected through the `app` test hooks per invocation → one readable envelope with the `run` gap; exit 2, or 1 beside a recorded warning.
- **Writer to analyzer** (behind the §15.1 prerequisite): a capture whose controller Deployment template has a projected `serviceAccountToken` volume decides both branches after the 4c.5 fix (before it, both are blocked).
- **Exit codes:** every existing fixture keeps its 4c.3 exit code except `writer/downstream-collector` (§15.6); the evaluated-set pin (§15.4).
- Goldens for text, JSON and YAML on every fixture, with the Snellius version normalized; the end-to-end memory budget (§15.8); `hack/live-check.sh bundle-analyze` with its exit oracle updated (§15.6), `--context` on the cluster calls only, and analyze run with no kubeconfig.

### 15.11 Open items (owner)
Proposed with D-043; each changes what gets built. The Codex reviews agreed with O9–O12; O13 is new in r6, O14 in r7.
- **O9.** A bundle whose manifest records a collector Snellius does not know (a downstream build's own collector, even when skipped) never decides 005 or 021 offline on `v0.10.0`, so it always has an offline gap. A collector registered in the binary but absent from the manifest does not count. Proposed: keep it a gap.
- **O10.** A recorded finding the offline run clears still counts for the exit code. Proposed: yes.
- **O11.** Offline recompute always runs; no opt-out flag, within the §15.8 budget. Proposed: yes.
- **O12.** The "cleared offline" fixture uses a test-only worker setting and a hook before `check`, with a real `/status` update. Proposed: yes; no hand-edited archive for an acceptance case, and no writer change.
- **O13.** Offline recompute in a downstream build covers only the stock kgateway install: an install that only a downstream detector finds reads as a `selection` gap (§15.2a), and a recorded finding never clears offline unless the stock build wrote the report (§15.2 step 4, O14). Proposed: yes for `v0.10.0`. A downstream build that wants offline checks registers an archive-only pack later, which needs a Snellius contract.
- **O14.** Record the producing module and registry kind, and each install's controller Deployment UID, in the check report (4c.5, before the kgwbundle `v0.3.0` tag, plan Task 19a), so offline clearance is limited to stock builds and to the same object (§15.1). Proposed: yes. Alternatives: never clear offline (the D-041 cleared-005 case cannot pass); clear only on bundles without an unknown collector (rejected: unsafe, a downstream build that adds only registry hooks passes it).
