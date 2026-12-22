# Decision log

Append-only. Newest at the bottom. Supersede, don't edit.

## D-001 — Build from scratch (2026-11-04, phase 0)
**Context:** Earlier prototypes exist: kgateway PR #13654 (closed unreviewed) forks about 19 files of gwctl, pulls in go-graphviz and has tests only for its printers.
**Decision:** Start a new codebase. Take ideas, not code: the relation-based resource graph, policy discovery through the Gateway API policy label, `check`, `analyze -f`, and a hook for vendor builds (program P-003).
**Alternatives:** Revive the PR — rejected: fork upkeep, heavy dependencies, thin tests.
**Consequences:** Gateway API logic comes from kgateway-ui packages (D-002), not from gwctl.

## D-002 — Libraries, not a backend (2026-11-04, phase 0)
**Context:** kgateway-ui exposes its Gateway API model and analyzer as versioned Go packages; krp is becoming the Envoy data-plane library.
**Decision:** Import both directly and talk to the cluster with the user's kubeconfig. No UI backend is needed (program P-004).
**Alternatives:** Thin client over the UI API — deferred; needs the UI running and its per-user auth.
**Consequences:** The CLI pins tagged versions of krp and kgateway-ui; contract changes flow through the program file.

## D-003 — No reimplemented translation or merge logic (2026-11-04, phase 0)
**Context:** Two tools computing effective policy or Envoy naming differently would contradict each other.
**Decision:** Effective policy, findings and Envoy → Gateway API mapping come from the shared libraries (program P-001). The CLI formats; it does not decide.
**Alternatives:** CLI-local logic for speed — rejected.
**Consequences:** Some CLI phases wait on library deliveries (edges E1–E3, E7).
**Superseded in part by D-024 (2026-11-22):** effective policy no longer comes from the shared libraries; they provide relations and naming only.

## D-004 — Vendor-neutral core (2026-11-04, phase 0)
**Context:** The CLI is headed for kgateway OSS.
**Decision:** No vendor or edition names in this repo. Vendor policy kinds plug in through a registration hook from outside (program P-002).
**Alternatives:** Build-tag variants in one repo — rejected: leaks vendor code into OSS.
**Consequences:** Phase 4 design defines the hook.

## D-005 — Light dependencies (2026-11-04, phase 0)
**Context:** go-graphviz in the prototype pulls in a WASM runtime to print DOT text.
**Decision:** Text graph formats (DOT, Mermaid) are written directly. Each new dependency is justified in the phase design.
**Alternatives:** n/a.
**Consequences:** No rendered images; users pipe DOT to their own tools.

## D-006 — Working name and home (2026-11-04, phase 0)
**Context:** The final name and repo are open; kgateway's security self-assessment already lists `kgwctl`.
**Decision:** Use `kgwctl` as the working name. The project moves into kgateway-dev/kgateway (roadmap Phase 5); maintainers decide the final name.
**Alternatives:** n/a.
**Consequences:** Keep the name in one place (root command, module path) so a rename is cheap.

## D-007 — `check` comes early, as its own phase (2026-11-04, phase 0)
**Context:** Users need a `check` command for CI gates and support triage, in the shape of earlier gateway CLIs: one-shot, scriptable, with exit codes. The roadmap had it in Phase 3, behind the data-plane work and the UI analyzer. The prior art's JSON mode exits 0 even when checks fail.
**Decision:** Phase 2 delivers a `check` MVP on the UI's existing health checks (edge E8): process health, failing status conditions (which include unresolved references), routes not attached, xDS rejections. Exit codes are identical across output formats. The full ranked analysis and `analyze -f` move to Phase 4.
**Alternatives:** Keep `check` in Phase 3 — rejected: blocks a stated requirement on unrelated work.
**Consequences:** Phases renumber: data plane 3, full analysis 4, policies 5, upstream move 6. Program edges E1, E3 and E7 move to the new phase numbers.

## D-008 — No compatibility with earlier kgwctl prototypes (2026-11-04, phase 0)
**Context:** Besides kgateway#13654, two earlier versions exist: an internal gwctl-based prototype (dormant since 2025-07, 12 release downloads) and a vendor CLI subcommand built from it. Neither reached OSS users; the OSS docs for it were removed in 2025-09.
**Decision:** Treat both as idea sources only, like D-001. No command, flag or output compatibility with them, and no migration path for the vendor CLI.
**Alternatives:** Keep the vendor subcommand's shapes so it can move onto this CLI — rejected: no evidence of use, and it would carry the gwctl-fork design forward.
**Consequences:** Command and output design is free in Phase 1. A vendor build may consume this CLI through the hook (P-002), but that is not a design constraint.

## D-009 — Extension API in Phase 1: library plus downstream main (2026-11-04, phase 1) — proposed, pending owner approval
**Context:** D-004 left the vendor hook to Phase 4. Every command added before then would have to be retrofitted. The CLI survey found the build-time model (an exported root-command constructor plus registries, as in cilium-cli and kgateway-ui's own D-003/D-038) the best fit for an OSS core with extended builds. Users of an older gateway CLI reported OSS and extended binaries drifting apart.
**Decision:** Phase 1 exports `pkg/cli` (`NewRootCommand(opts...)`, `Execute`) with options for name, kgateway-ui extension registry, extra commands and build info. Everything else is `internal/`. `examples/downstream` is built in CI.
**Alternatives:** PATH plugins (`kgwctl-<name>`) — rejected as primary: plugins can't see the shared model, so vendor kinds would be missing from `get`/`describe`. Fork per vendor — rejected: permanent rebase cost.
**Consequences:** Supersedes the "Phase 4 design defines the hook" consequence of D-004. `pkg/cli` is a semver contract from `v0.1.0`. Later phases extend the registry, not the CLI options, where possible.

## D-010 — Phase 1 design approved; support bundle phase (2026-11-05, phase 1)
**Context:** Phase 1 design r4 and plan r3 passed four Codex review rounds. Research ranked a support bundle the second most frequent support ask, and "Accepted, but rejected by Envoy" the costliest theme.
**Decision:** The owner approved the design, the plan, every *(our call)* item in the design, D-009, and envtest as a test-only dependency. The roadmap gains Phase 4 "Support bundle" (secrets redacted by default). Phase 2 builds the xDS-rejection check first and adds version skew.
**Alternatives:** Bundle at the end of the roadmap — rejected: its demand is higher than analysis or policies.
**Consequences:** Phases renumber: full analysis 5, topology and policies 6, upstream move 7. Program edges E3 and E7 move to CLI Phases 5 and 6. D-009 is accepted.

## D-011 — No maintainer proposal for now (2026-11-05, phase 1)
**Context:** Program P-005 asked for early maintainer buy-in through a short proposal. The owner leads both the vendor product and most of the kgateway maintainers, so direction is already aligned, and the project is not ready to be announced.
**Decision:** Don't file the proposal. The draft (`docs/phases/phase-1/maintainer-proposal.md`) stays as a reference for when the project goes public.
**Alternatives:** File now — rejected by the owner.
**Consequences:** P-005 is deferred in the program file. Phase 1 has no proposal step; the question returns at Phase 7 (upstream move) at the latest.

## D-012 — `get` details settled during sub-phase 1.2 (2026-11-05, phase 1) — our call, owner may override
**Context:** Implementing `get` raised cases design §3.1 and §6.2 left open or worded loosely. Each was ruled during implementation (SDD ledger R15–R28) and checked by task reviews and the Codex sub-phase review.
**Decision:**
- INSTALL shows in table and wide output, on every attributed kind, whenever more than one install is detected. It lists every owning install, or `unknown` when ownership inputs are not ok.
- ROUTES is the library's linked-route count for the Gateway plus ` (n not accepted)`; `-` marks an object no install indexes.
- The policy ANCESTORS denominator counts each distinct ancestorRef once, even when two controllers write it.
- For a parent with only foreign status entries, the owning install's index state (`unwatched`, `declared`) wins over `other`.
- A condition with no `observedGeneration` and status Unknown is never stale: an object condition renders `Unknown (<Reason>)`, not `<stale>`, and the same rule applies to per-parent and per-ancestor entries.
- `get <kind> <name>` bypasses the hiding rule. With several kinds and a name, a kind without the object fails the command: exit 1, empty stdout.
- `--install` naming no detected install is exit 1 when ownership inputs are ok; otherwise a warning, and nothing is hidden.
- Overlapping kind arguments (`ls,xlistenersets`) list each object once; the alias table wins.
**Alternatives:** kubectl-style partial output for multi-kind named lookups — rejected: stdout stays empty on every error (§8).
**Consequences:** Design §3.1 and §6.2 updated to match. `describe` (1.3) reuses the same cells.

## D-013 — `describe` details settled during sub-phase 1.3 (2026-11-06, phase 1) — our call, owner may override
**Context:** Implementing `describe` and freezing its JSON schema raised cases design §3.2 left open. Each was ruled during implementation (SDD ledger R29–R33) and checked by task reviews and the Codex sub-phase review.
**Decision:**
- `describe <kind> <name>` shows an object even when `get` would hide it; without an owning install, its relations are the declared form.
- A Gateway's notAccepted list is the rejected set `get` counts; pending, unwatched and declared links are a separate pending list.
- The Describe JSON item is structured: absolute ref objects, conditions as fields, booleans for declared and mirror. An unknown listener is omitted. Age is text-only.
- With index inputs down, parent states still come from status, relations show as unknown, and `resolved` is absent. Ownership-input failures reach `incomplete` for every attributed kind.
**Alternatives:** Display strings in JSON (as text prints them) — rejected: JSON is the stable interface (§8).
**Consequences:** `docs/output.md` documents the schema; `TestOutputDocMatchesSchema` keeps it in step with the Go types.

## D-014 — `check` is a support first look (2026-11-10, phase 2)
**Context:** The roadmap framed `check` as a CI gate after install or upgrade, and split checks between Phase 2 and Phase 5. Snellius now ships all 26 checks (E3).
**Decision:** `check` is a support engineer's first command on a cluster they troubleshoot. It runs all 26 checks in Phase 2; text for reading and pasting, `-o json|yaml` as the full mode.
**Alternatives:** CI gate first — rejected by the owner; Phase 2/5 split — outdated once E3 shipped.
**Consequences:** Roadmap Phase 2 reworded; Phase 5 keeps only `analyze -f`.

## D-015 — Deferred from Phase 2 (2026-11-10, phase 2)
**Context:** Phase 2 keeps to the support first look.
**Decision:** Defer `--only`, `--exclude`, `--fail-on` (until a CI user asks); controller logs as evidence; the `pkg/cli` facade for vendor cluster commands (Phase 1 carry-over, to the phase that first needs it); `-o agent` (next step after Phase 2, roadmap).
**Alternatives:** Keep them in Phase 2 — rejected by the owner.
**Consequences:** Exit 1 counts error and warning findings; info never fails a run.

## D-016 — No cluster-derived timing; `--live` instead of `--wait` (2026-11-10, phase 2)
**Context:** Grace periods and holds (003's 60s, 018's 5m) live in engine memory, so a one-shot run can't decide them. Seeding them from cluster timestamps was analysed with Codex and the Snellius session.
**Decision:** Don't derive timing from the cluster: deletions, controller requeues, webhook changes and clock skew leave no usable timestamp, which gives early or false findings. Instead `check --live` keeps one engine running for a bounded time (default 6m): progress on stderr, one report on stdout, stops at `--timeout` or Ctrl-C, never on "nothing pending". Holds come from the engine (E9, snellius#33).
**Alternatives:** `--wait` (no progress) — the owner prefers `--live`; cluster-derived timing — rejected under KISS.
**Consequences:** A plain `check` shows held checks as "still deciding" with their decision time and suggests `--live` only with that reason.

## D-017 — Controller metrics and proxy stats on by default (2026-11-10, phase 2)
**Context:** 001, 007, 024, 025 and 026 need controller metrics or Envoy stats, read through the apiserver's `pods/proxy`; Phase 1's ClusterRole excluded it.
**Decision:** `check` reads them through `pods/proxy` by default. A denied read puts those checks under "Not checked" with the RBAC line to add. No port-forward.
**Alternatives:** An opt-in flag — rejected: the default first look would miss xDS rejections; cache inputs only — rejected.
**Consequences:** `docs/rbac.yaml` gains `pods/proxy` get, Events, Services, EndpointSlices.

## D-018 — kgwctl releases depend on final Snellius releases (2026-11-10, phase 2)
**Context:** E9 shipped as Snellius `v0.7.0-alpha.1`.
**Decision:** Development may depend on a Snellius pre-release. A kgwctl release only ever depends on a final Snellius release.
**Alternatives:** Release on a pre-release — rejected by the owner.
**Consequences:** No kgwctl release tag while go.mod names a Snellius pre-release.

## D-019 — Support bundle: agctl prior art, CLI only (2026-11-17, phase 4)
**Context:** `agctl bug-report` (agentgateway#3991) ships a support bundle much like Phase 4. It is numbered after Phase 2's D-014 to D-018, which merged later.
**Decision:** Phase 4 borrows three ideas from it: kind discovery by CRD category, partial results with `errors.txt`, and previous-container logs only after a restart. The bundle stays a CLI feature, with no shared library for now.
**Alternatives:** A Snellius "download bundle" — deferred: a bundle crosses Snellius's per-Gateway authorization (Snellius D-013). The owner revisits it after Snellius Phase 12.
**Consequences:** Phase 4's design settles Secret and ConfigMap capture and the `pods/log` RBAC grant. Collector, manifest and redaction interfaces stay free of CLI concerns, so they can move to Snellius `pkg/` later.

## D-020 — Ctrl-C ends `check --live` like `--timeout` (2026-11-20, phase 2)
**Context:** Design §15 kept exit 2 for an interrupted `--live` and said to revisit it if it annoyed in use. In the owner's try-out, Ctrl-C printed the report and then `Error: interrupted`, which read like a crash.
**Decision:** A Ctrl-C during `--live` after an install was found prints the report, then `Stopped by Ctrl-C.` on stderr. The findings decide the exit code, as with `--timeout`. Exit 2 keeps meaning "could not check": a plain `check` interrupted, or `--live` interrupted before an install was found. The text footer says "stopped by Ctrl-C" or "stopped at --timeout"; JSON keeps `stopReason: interrupted`.
**Alternatives:** Keep exit 2 and only reword the message — rejected by the owner: the report is a valid check of the state the user watched.
**Consequences:** Scripts tell a deliberate stop from a failure by exit code. Design §3.2, §3.4 and the README updated (sub-phase 2.5).

## D-021 — `proxy routes` reads the config dump over port-forward (2026-11-20, phase 3)
**Context:** kgateway binds Envoy admin to 127.0.0.1:19000. `pods/proxy` reaches only the Pod IP, and the 9091 stats listener doesn't serve `/config_dump` (measured on v2.5.1). D-017 keeps `check` on `pods/proxy`.
**Decision:** Live `proxy routes` port-forwards to 19000 and sends only `GET /config_dump`, with a 30 s deadline and a 64 MiB cap. `create pods/portforward` is a separate, optional Role. `--file` needs no cluster access.
**Alternatives:** `pods/exec` — more power than port-forward. The controller's `/snapshots/xds` — intended config, not what Envoy accepted. A config_dump route on the stats listener — needs a deployment change; possible upstream opt-in later. File only — loses the live view.
**Consequences:** `docs/rbac.yaml` and the README say the grant also allows Envoy admin writes. The base reader role is unchanged. Reviewed with Codex (2026-11-20).

## D-022 — xdsview owns the Envoy view (2026-11-20, phase 3)
**Context:** xdsview's tree renderer is internal, its model lacks listener state, and it has no effective filter chain per route. Snellius Phase 12 (E4) will read the same model.
**Decision:** The renderer, effective chain and listener state go into xdsview (E11, xdsview#27). kgwctl writes no Envoy parsing or tree of its own; it owns access, origins input and the JSON envelope.
**Alternatives:** A tree in kgwctl over `model` — two views of filter order that drift, and Snellius gets neither.
**Consequences:** Sub-phase 3.2 waits on an xdsview minor release. 3.1 ships on v0.3.0.

## D-023 — Add-on commands such as a local MCP server ship in downstream builds (2026-11-21, phase 3)
**Context:** A local MCP server (`kgwctl mcp`, program edge E10) and traffic debugging were candidates for this CLI. The owner may build them outside this repo. kgwctl moves into kgateway (Phase 7) and must stay vendor-neutral, with no dependency on code outside the program (E6).
**Decision:** kgwctl does not ship `mcp` or debug commands. A downstream build adds them through `pkg/cli` (`WithCommands`, `WithRegistry`; D-009), as `examples/downstream` shows. `-o agent` stays here: it is output, not a server.
**Alternatives:** An MCP command in kgwctl over a shared tool set — ties kgwctl to that tool set's license and roadmap.
**Consequences:** `pkg/cli` is a contract for downstream builds: breaking changes need a version bump and the downstream example as the test. E10's consumer is a downstream build, not kgwctl.

## D-024 — The controller owns policy semantics; Phase 6 shows evidence, not an effective-policy model (2026-11-22, phase 4)
**Context:** kgateway's controller owns policy resolution, precedence, inheritance, merging and translation. Phase 6 assumed a library (E7) would give `describe` the attached and effective policies. A library outside the controller can only approximate those rules, and an approximation that disagrees with the controller misleads more than no answer.
**Decision:** kgwctl does not compute or promise effective policy. Phase 6 shows four kinds of evidence and links them:
1. declared policies and their `targetRefs`/selectors, as written;
2. the controller's status conditions on those policies and targets;
3. what Envoy runs for a route or listener, from xdsview;
4. links between them, each marked verified, inferred or unknown.

Each source verifies only its own claim:

| Source | Verifies | Does not verify |
|---|---|---|
| `route_source` route metadata | the originating route, rule and match of an Envoy route | which policy won, merged or produced a filter |
| A route's `merge.*` metadata | the policy IDs merged at that route's level | which level (listener, virtual host, route) governs a request |
| A policy's status condition | the controller's result for the target, controller and generation the condition names | targets, controllers or generations it does not name |
| Envoy config dump | what one replica ran at capture time | other replicas, or later times |

A link is `verified` only when one of these sources states it for the objects shown. It is `inferred` when it comes from names or selectors. It is `unknown` when evidence is absent, stale (another generation) or ambiguous. Per-target policy status is attachment evidence with at most a lossy hint of effect, not resolution (P-008). No effective-policy view is planned.
**Alternatives:** Snellius's policy model as the effective view (E7 as written): rejected as authoritative, because it re-derives controller rules. It is still usable as an inferred link if marked so.
**Consequences:** Supersedes D-003's "effective policy from the shared libraries": libraries may provide relations and naming, never semantics. E7 is redefined in the program file (P-008): declared policies, controller-reported attachment, and a route's `merge.*` policy IDs, from the Snellius Phase 8 declared-policy model and xdsview `origin.Policies` (E5, E13). Listener, RouteConfiguration and virtual-host metadata have no provider yet. Anything beyond controller-reported evidence stays out of scope. The deferred `proxy diff` (generic intended-versus-accepted) is dropped from the roadmap. A data-plane convergence candidate takes its place: it reads the raw per-replica evidence the support bundle keeps, and gives a stale-config verdict only with comparable controller evidence.

## D-025 — Envoy admin reads are an allowlist of operations (2026-11-22, phase 4) — accepted by the owner 2026-11-22
**Context:** D-021 limits port-forward to one `GET /config_dump`. The support bundle also needs the config dump with endpoints, `/stats` (text readouts such as `version_text`), `/server_info`, `/certs` and `/clusters`.
**Decision:** `proxydump` sends only fixed operations. Each binds port, method, path and exact query; callers pick one by constant, and no API takes a path:

| Operation | Request |
|---|---|
| `config-dump` | `GET :19000 /config_dump` |
| `config-dump-eds` | `GET :19000 /config_dump?include_eds` |
| `stats` | `GET :19000 /stats` |
| `server-info` | `GET :19000 /server_info` |
| `certs` | `GET :19000 /certs` |
| `clusters` | `GET :19000 /clusters` |

An unknown operation fails before a stream opens, and redirects are refused. `proxy dump` and `proxy routes` keep `config-dump`. The bundle uses `config-dump-eds` by default; `--no-endpoints` uses `config-dump` and skips `clusters`. No controller admin path is on the list: kgwctl does not read controller admin paths.
**Alternatives:** One path per command, as D-021 has it — the bundle would need its own transport. A path allowlist without the query — cannot express `include_eds`. Any GET — opens admin endpoints whose output nobody reviewed.
**Consequences:** The `pods/portforward` grant and its warning are unchanged. A new operation needs a decision entry.

## D-026 — Redaction is a mandatory stage of the bundle writer (2026-11-22, phase 4) — accepted by the owner 2026-11-22
**Context:** A bundle leaves the customer's trust boundary. Envoy redacts only fields it marks sensitive. Header values (including values kgateway resolves from a Secret), ext-auth `headers_to_add`, `initial_metadata`, inline JWKS, Lua code, transformation templates and `last-applied-configuration` carry secrets past it.
**Decision:** Collectors hand typed content to the writer, which runs the redactor for that type and refuses undeclared types.
- Every header value in header-mutation structures, header modifiers, ext-auth `headersToAdd`, tunnel headers and `initialMetadata` is redacted, whatever the header's name. Names are kept.
- Envoy debug header lines keep values only for an allowlist of non-secret names (`:authority`, `:method`, `:scheme`, `:status`, `content-type`, `content-length`, `user-agent`, `x-request-id`, `x-envoy-*`).
- Inline JWKS are rebuilt as `{"keys":[...]}` from a typed public projection per `kty` (RSA `n`, `e`; EC `crv`, `x`, `y`; OKP `crv`, `x`; plus `kid`, `alg`, `use`, `key_ops`, `x5c`, `x5t`, `x5t#S256`). Any other shape or type is redacted whole.
- Prometheus content must parse as text exposition, or it is dropped with an error. Label values and comments get the pattern pass.
- Remote errors are recorded as HTTP status and Kubernetes reason/code only, never bodies. The bundle's client transport replaces non-2xx bodies with a code-and-reason status before any error string is built, which covers the reused `check` path. It first reads at most 4 KiB of a pods/proxy 502/503 body to mark "connection refused"; the body is never stored. `proxydump`'s port-forward status errors carry code and reason only, in every command. Other error text, including panic values, is redacted and cut at 512 bytes.
- No context name in file or member names; path components only from validated Kubernetes names or constants; operation codes, not text; flag values only for enum, numeric, duration and boolean flags; map keys shown as `[key]` in redaction locations.
- Structured rules for objects and JSON, a pattern pass for text, the marker `[redacted]`, and a `redactions.json` report without values.
- kgwctl makes no API request for Secrets or ConfigMaps in Phase 4. A guard on every bundle-owned client refuses such requests before they are sent, and the object Sink refuses both kinds. Derived artifacts can still carry values the controller resolved from Secrets; the redaction above covers known structures and patterns.

Downstream collectors are trusted in-process code. The Sink and the guard protect against their mistakes, not against malice.
**Alternatives:** Redaction per collector — a downstream collector could skip it. Header redaction by name — misses a Secret-backed custom header. Hashing values — low-entropy secrets can be guessed offline.
**Consequences:** Redaction is tested on the extracted archive with a canary corpus per artifact class. Its limits are documented in docs/bundle-threat-model.md and the README.

## D-027 — The Sink re-reads Pods and records intentional omissions (2026-11-23, phase 4) — accepted by the owner 2026-11-23
**Context:** Review item P4-2 (4.2). A collector sets `Source.Identity` before it writes, so a streamed capture (logs, metrics) cannot report the re-read that §8.2 requires after the read ends. A capture skipped on purpose (Pod not running, no install, no metrics port) has no way to be recorded except as an error.
**Decision:**
- Every Sink write method takes a leading `context.Context`, e.g. `Text(ctx, Path, io.Reader, Source) error`.
- When `Source.Pod` is set, `Namespace` and the expected `UID` are required. After the content is read, also when it was cut, the Sink re-reads the Pod with the guarded client, bounded by `--request-timeout` and the capture context, and publishes the outcome with the item under the writer lock. A write that already failed is not re-read. `Source.Identity` is output only; a value passed in is rejected.
- `Omit(Path, Source, OmitReason) error` records an item that was not captured on purpose. The reasons are fixed: `not running` and `no install` give `skipped`, `no metrics port` gives `disabled`. An omission has no archive member, size, redactions entry or `errors.txt` line, claims no path and does not degrade its collector. After the seal it returns `ErrSealed`.
- At the seal a pending re-read result is discarded. Pod text kept by the seal gets `reread-failed`.
- `verified`, `changed`, `gone` and `reread-failed` are metadata. None makes an item or collector fail.
**Alternatives:** An item handle with a one-shot `SetIdentity`: collectors can forget it, and a failed write has no handle. A path-based `Identity` amendment plus `Outcome`: a wrong path can amend another item, and the writer needs an amendment index.
**Consequences:** `pkg/bundle.Sink` changes before any release; the 4.2 collectors and `examples/downstream` move to it in the same task. One GET per Pod capture, on the collector's own worker. Design §5 and §8.1–§8.4 updated.

## D-028 — The reader role lists resources explicitly, guarded by a test (2026-11-24, phase 4) — decided by the owner 2026-11-24
**Context:** The bundle lists every served Gateway API kind. Gateway API v1.7.0 serves UDPRoute and three experimental kinds the `kgwctl-reader` ClusterRole did not grant, so a reader-only bundle recorded them as `denied`.
**Decision:** `docs/rbac.yaml` names every resource; no `*` in `resources` or `apiGroups`. `TestReaderRoleCoversServedKinds` fails when a test CRD in a group the bundle lists has a kind the role lacks. Each bump of the test CRDs follows the checklist in `internal/testenv/testdata/crds/README.md`: diff the CRDs, review new kinds (RBAC, support) and changed kinds (served versions, credential fields for redaction).
**Alternatives:** `resources: ["*"]` per group: covers new kinds without a change, but admission policies and security reviews often reject a wildcard Role. Listing only registry kinds: drops new kinds from the bundle without a trace.
**Consequences:** Each new kind needs a one-line RBAC change, which the test enforces on the next CRD bump. On a cluster running a newer Gateway API than the test CRDs, a reader-only bundle shows the new kind as `denied` with a reader grant line only when the resources collector discovers and lists it. The collector finds a kind on one of two paths. The first is the preferred-version scan, which takes a resource in its group's preferred version when the group is listed whole or the resource has the `kgateway` category. The second is registry resolution, which takes a `collect.Registry` descriptor in any of its served versions, in any group or category. Both paths leave out subresources, resources without the `list` verb, and cluster-scoped kinds other than GatewayClass. On a live cluster, a served kind outside `collect.Registry` is collected without the ownership filter, or is missed when it is served only in a non-preferred version, until it is added to that list. An unregistered route can be archived without its backend Service namespaces being added to workload collection, because that expansion walks only registry kinds.

## D-029 — The public Sink has no generic JSON or config-dump method (2026-11-25, phase 4) — decided under the owner's delegation 2026-11-25
**Context:** Phase 4 review finding 10. `Sink.JSON` accepts any JSON document and applies only generic rules. `Sink.ConfigDump` does the same with the Envoy rules, at any path. A collector that passes a serialized Kubernetes object through either skips kind redaction and the Secret and ConfigMap refusal. Detection by shape cannot be complete: nested objects, stripped type metadata and objects serialized into strings all escape it. kgwctl's own report envelopes would also match it falsely. The owner asked for the best design, verified with Codex, since no downstream collector outside our control exists (reviews: `.agents-tmp/sink-json-design-codex.md`).
**Decision:**
- `pkg/bundle.Sink` drops `JSON` and `ConfigDump`. Downstream collectors write Kubernetes resources and lists through `Object`, plain text through `Text` and metrics through `Prometheus`.
- Built-in JSON artifacts (check report, `version.json`, Envoy `server_info`, `certs` and `config_dump`) use internal writers that only built-in collectors can reach. Each owns its redaction, as D-026 requires; the config dump keeps the config-dump rules.
- `Object` refuses an object or List item without a kind, since both the refusal and the kind rules need it.
- A new structured format needs a reviewed schema and its own writer.
**Alternatives:**
- Route objects in `JSON` to the Object rules: a heuristic with false negatives, and it misreads kgwctl's own envelopes.
- Refuse objects in `JSON`: the same false negatives, and a false positive loses a whole artifact.
**Consequences:** A downstream call to `Sink.JSON` or `Sink.ConfigDump` fails to compile. A kind-less object, such as one from a typed clientset list, is a failed item with reason `missing kind`. `examples/downstream` and the README extension-point text change. The downstream build is told the new contract. Check findings carry opaque `json.RawMessage` evidence. Projecting it to known fields is a separate item for the owner.

## D-030 — The bundle seals an archive once its output exists (2026-11-25, phase 4) — decided by the owner 2026-11-25
**Context:** Phase 4.5 reviews (4.5-codex.md #2, -r2, -r3). Whether a troubled install detection gave a partial archive (exit 0) or no archive (exit 2) depended on classifying the error. Each review round found another case on the wrong side: a TLS handshake timeout, an HTTP 504, an `--install` pin that a partial model could not confirm. A support engineer gets nothing from a run that removes its own output.
**Decision:**
- Once the output file or stream is created, `kgwctl bundle` always seals an archive. This includes no reachable cluster, a detection error of any kind, and `--install` naming no detected install. The manifest records `inventory/detection` with its outcome (`failed`, `timeout` or `denied`) and a fixed reason. The collectors that never ran are recorded the same way they are after a detection timeout.
- Exit codes (design §3.1):
  - 0: the archive holds cluster data.
  - 2: no archive was written, or the archive holds no cluster data. The archive holds cluster data when a collector other than `version` finished `ok` or `partial`, or any item other than `cluster/version.json` was written `ok`. `version.json` is excluded because it carries kgwctl's build data even when the cluster never answers. Causes of no archive: a usage error, an output that exists or cannot be created, a fatal write failure, or an interrupt.
  - stderr says which case applies.
- An interrupt (Ctrl-C, or the caller cancelling the command context) keeps today's behaviour.
- Errors before the output is created keep exit 2 with no archive. Examples: no kubeconfig, an unknown context, invalid flags.
**Alternatives:** Classify detection errors as timeout or fast failure (4.5 S3/S8). Every new transport or server failure mode needs its own rule, and the reviews kept finding more.
**Consequences:**
- The error classifier (`timeoutClass`, the `reached` logic) goes away.
- A run against a dead cluster leaves a small archive and exits 2, so scripts that test for the file must also check the exit code.
- Design §3.1 and §3.2 and docs/output.md change.

## D-031 — Migrate to xdsview v0.7.0 before the first release (2026-11-27, phase 4 close) — decided by the owner 2026-11-27
**Context:** Phase 4 closed with xdsview v0.7.0 (E15, kgwctl#15) and Snellius v0.9.0 (E7, `install.Scope.Excluded`, kgwctl#16) both released. kgwctl has no release yet. The E15 migration moves every command's JSON and YAML to `kgwctl.kgateway.dev/v1alpha2`, including the bundle's `manifest.json`.
**Decision:**
- The next phase is Phase 4b: migrate `proxy routes` to xdsview v0.7.0, bump Snellius to v0.9.0, move the envelope to `v1alpha2`, then tag `v0.1.0`. Phase 5 (full analysis) keeps its number.
- `v0.1.0` is tagged when Phase 4b closes. It depends on final Snellius and xdsview releases only.
**Alternatives:** Tag `v0.1.0` now on `v1alpha1`. Rejected: the first format people script against would change in the next release, and no one waits on a release.
**Consequences:** Phase 4b is a planned phase with its own design, Codex review and live check. Downstream builds (D-023 in xdsview) replace the kgateway module, so the module set kgwctl composes is a `pkg/cli` seam, and downstream goldens differ from kgwctl's.

## D-032 — `proxy routes` takes a route selection strategy (2026-11-27, phase 4b) — decided by the owner 2026-11-27
**Context:** Under xdsview v0.7.0, `kgateway.Select` leaves a route ambiguous when only the cluster's HTTPRoutes (Known) narrowed its readings to one. kgwctl's selection has been strict so far (D-022). krp also selects such a route (xdsview D-022). The owner wants both behaviours available in kgwctl.
**Decision:**
- `proxy routes --select exact|strict|known`, default `strict`. Each value adds one kind of evidence to the one before it.
- `exact` (added by the owner 2026-11-27): only a route whose one reading has certainty `exact` is selected; with `--rule`, its rule index must be exact too. With kgateway, exact readings come from route metadata. A route `strict` would select on an inferred reading is listed as inferred, not matched. Works with `--file`.
- `strict`: a route Known narrowed to one reading stays ambiguous and is listed, never selected.
- `known`: such a route is also selected when the one reading Known kept matches the query. Text and JSON mark it as chosen from known HTTPRoutes, and JSON records the strategy used.
- `--select known` needs the cluster's HTTPRoutes, so with `--file` it is a usage error.
**Alternatives:** Strict only (the previous rule); `known` as the default (rejected: Envoy can still serve a deleted HTTPRoute's route, so the default never guesses).
**Consequences:** `--select known` uses krp's rule. krp narrows with `--route` alone and kgwctl with the cluster's HTTPRoutes, so the two can differ. Scripts can tell how each route was chosen.

## D-033 — Downstream builds set the provenance modules through `pkg/cli` (2026-11-27, phase 4b) — decided by the owner 2026-11-27 (design approval)
**Context:** xdsview v0.7.0 composes claims from modules (xdsview D-023). A downstream build replaces the kgateway module with its own module that wraps it, under its own name. Claim IDs embed the module name and mean something only within one `Compose` result.
**Decision:** `cli.WithProvenanceModules(m ...provenance.Module)` replaces the module set `proxy routes` composes. The default is `kgateway.New()`, and an empty call keeps it. Repeated calls add to one set, as `WithBundleCollectors` does. kgwctl reads claims only through `Resolve`, `ResolveMirror`, `Records`, `Select`, `Narrow` and the assertion types. It never reads `Claim.Module` or `kgateway.ModuleName`, and a test enforces this. The `proxy routes` output carries no claim ID and no module name. `Compose` puts the claim ID, and so the module name, into the message of `claim-dropped` and `link-dropped` warnings; kgwctl never copies that message, it keeps the code and subject and writes its own message. Duplicate module names make `proxy routes` exit 2.
**Alternatives:** Append downstream modules to the default (rejected: a wrapper would duplicate the kgateway claims). Expose claim IDs (rejected: not stable, and they change with the module name).
**Consequences:** A wrapper that adds no claim gives byte-equal output. A wrapper that adds claims gives its own goldens. `pkg/cli` exposes an xdsview type, so a downstream build uses kgwctl's xdsview minor.

## D-034 — `proxy routes` JSON is kgwctl's own payload (2026-11-27, phase 4b) — decided by the owner 2026-11-27 (design approval)
**Context:** v1alpha1 embedded xdsview's model, so every xdsview model change was a kgwctl schema change. xdsview v0.7.0 splits execution (snapshot, chains) from provenance (claims).
**Decision:** `ProxyRoutes` is a tree of kgwctl types: listener, filter chain, virtual host, route. Each route carries its readings, runtime filter chain with attribution, policies, backend and actions. Policy records stay on their own level, labelled with it, and are never merged. Raw `typedConfig`, `typedPerFilterConfig` and `metadata` are left out; `proxy dump` has the raw dump. Occurrence IDs are exposed as `id` and are valid only within one document. Warnings are one deduplicated list of every parser and index warning of the whole dump: JSON carries it as `warnings`, and the text prints it once at the end, with none inline. A network or HTTP filter carries a typed `configSource`: `ecds` or `ecdsDefault` when xdsview resolved the ECDS config, `unresolved` when it could not establish the config for that occurrence (missing, ambiguous, or any network filter with discovery). Execution state (`runs`, `state`) is copied from xdsview and is independent of `configSource`; an unresolved filter can still be `runs: no`. Each HCM's `routeConfig` names its source ID. The payload is a presentation projection: Phase 6 joins runtime policy evidence on `RouteConfigUse.Source` with the full snapshot and claim index, never on this JSON. A test fails when an xdsview model field is neither mapped nor listed as left out.
**Alternatives:** Embed xdsview's v0.7.0 model and claims, as krp does (rejected: it ties kgwctl's schema to xdsview and exposes module claim IDs). Keep the raw config (rejected: it is the main place for credentials Envoy does not redact).
**Consequences:** kgwctl maps new xdsview fields by hand, and the coverage test flags them on each bump.

## D-035 — Release `v0.1.0` with a script; the version comes from build info (2026-11-27, phase 4b) — decided by the owner 2026-11-27 (design approval)
**Context:** `go install …@v0.1.0` passes no ldflags, so the client printed `dev`. kgwctl has no release tooling.
**Decision:** `cmd/kgwctl` takes the version from ldflags, else `debug.ReadBuildInfo` (the module version and `vcs.revision`), else `dev` and `unknown`. `hack/release.sh <tag>` builds linux and darwin for amd64 and arm64 with ldflags. It packs each binary with LICENSE and README, writes SHA-256 checksums, checks `version --client`, and prints the next steps. Each tag builds into its own empty directory, and a dry run writes only to a separate directory. A dry run never writes a publish manifest or prints publish steps. A real build refuses a dirty tree and a HEAD that is not the tag commit. Checksums and the publish file list name exactly the four archives of that build. The controller pushes the exact tag, checks the remote tag against `commit.txt`, checks a clean `go install …@<tag>`, then runs `gh release create --verify-tag` with the listed files. The script never pushes or publishes.
**Alternatives:** goreleaser or a CI release job (rejected for now: more machinery than one release needs).
**Consequences:** Releases are manual. A CI job can call the same script later.

## D-036 — `v0.1.1` takes xdsview v0.7.2 and drops the index-certainty normalisation (2026-11-28, v0.1.1) — decided by the owner 2026-11-28 (owner request)
**Context:** Up to xdsview v0.7.1, the merge of agreeing `RouteSource` readings preferred an unset `IndexCertainty` on a tie in effective index certainty. kgwctl therefore recomputed the index certainty per claim and normalised the narrowings of `--select known` before `provenance.Labels`, so an explicit `inferred` marker kept `(partly from name)` (DD-4, DD-6). xdsview v0.7.2 keeps the explicit value on a tie, in `Resolve` and in Labels' narrowed merge (kgwctl#18).
**Decision:** `v0.1.1` builds on xdsview v0.7.2. kgwctl reads `Resolve`'s candidates as they are and passes the chosen narrowings to `Labels` unchanged. `--select exact --rule` still treats an unset index certainty as the reading's own certainty.
**Alternatives:** Keep the normalisation on v0.7.2 (rejected: it duplicates the library's merge and could drift from it).
**Consequences:** Text and JSON are unchanged, and the recorded-dump goldens stay the same. The merge rule for index certainty now lives only in xdsview; `notExact` still reads an unset index certainty as the reading's own certainty.

## D-037 — Bundle analysis before full analysis (2026-11-28, between phases) — decided by the owner 2026-11-28 (owner request)
**Context:** kgwctl cannot analyze a bundle. The bundle holds the `check` report from collection time, and `proxy routes --file` reads one extracted config dump. Some platform teams don't want a UI with cluster-wide read access in production. Snellius could show a bundle in an environment with no access to the cluster, so data flows one way (program edge E16, snellius#74). The Snellius engine reads a `cache.Snapshot` through `cache.Snapshotter`, so its rules can run on a snapshot built from files.
**Decision:** A new Phase 4c, "Bundle analysis", comes before Phase 5. It adds `kgwctl bundle analyze <archive>`, which runs the Snellius checks and xdsview on a bundle without the cluster. It also adds EndpointSlices and namespace labels to the bundle. The bundle-to-snapshot reader is shared with Snellius; where it lives is decided with Snellius in the Phase 4c design. Phase 5 reuses it for `analyze -f`.
**Alternatives:** Phase 5 first (rejected: the bundle is what support already receives, and it gives Phase 5 its file-to-snapshot input). A separate UI tool for bundles (rejected: it would copy the Snellius views and rules). Collecting bundles on a schedule (rejected: users can schedule `kgwctl bundle` themselves, and the tooling ships nothing for it).
**Consequences:**
- The bundle format becomes a contract with Snellius and is versioned (E16).
- `bundle analyze` must report coverage from `manifest.json`, so absent, denied or uncollected data is never reported as clean.
- Checks that need data over time cannot decide from a bundle, and convergence stays `unknown` (E14).
- An agent analyzer reads the `bundle analyze` JSON. kgwctl ships no agent; logs in a bundle are untrusted input for any agent.
- Phase numbers 5–7 stay the same.

## D-038 — No alert context in bundles (2026-11-29, phase 4c design) — decided by the owner 2026-11-29 (owner request, Codex consulted)
**Context:** The Phase 4c design (r5) added `--alert-time`, `--alert-code`, `--alert-install` and `--alert-cluster` to `kgwctl bundle`. kgwctl only copied them into `manifest.json`, and `bundle analyze` showed them with the alert-to-capture gap and a note from +5 minutes. They changed nothing that is collected or found.
**Decision:** Drop the alert flags, the manifest `alert` field, the JSON `alert` and `alertGap` fields and the 5-minute note. The header keeps the capture start and end.
**Alternatives:** Keep the four flags (rejected: the operator's ticket already holds the alert, and the capture time gives the delay). One free-text field (rejected: it still needs validation, redaction and a schema field).
**Consequences:**
- Exit codes, coverage, the 4c.4 recompute and Snellius bundle mode don't depend on it.
- An optional manifest field can be added later without breaking older readers; removing a shipped one could break consumers.
- Owner input 3 on snellius#74 (show alert context in the view) is dropped.

## D-039 — Payload decode failures are gaps; structural budget by peak memory (2026-11-30, sub-phase 4c.1) — author rulings R11 and R12, owner approved the second fix round 2026-11-30 (Codex consulted)
**Context:** The 4c.1 Codex reviews ([`4c.1-codex.md`](phases/phase-4c/reviews/4c.1-codex.md) #9, [`4c.1-codex-r2.md`](phases/phase-4c/reviews/4c.1-codex-r2.md)) found that payload limits were left to each consumer, config dumps reached the Envoy parser unchecked, and the YAML node budget allowed about 780 MiB of allocation for one decode. Design R3 still listed hostile YAML among archive rejections.
**Decision:**
- A payload member that fails the shared bounded decode is an unusable item (a coverage gap). Only format metadata failures reject the archive.
- Config dumps pass a shared, allocation-light JSON depth and node pre-check; a failure makes that replica's dump unusable.
- The YAML and JSON structural budgets are set against a measured peak memory per decode. Kubernetes-object payloads allow no aliases.
- The writer applies the same structural limits when it commits an object and records an object over them as a gap, so a writer bundle never holds an object the reader refuses.
**Alternatives:** Reject the archive on any payload decode failure (rejected: one bad member hides all other evidence). Keep the 2Mi node budget (rejected by Codex for a UI that opens untrusted bundles). A streaming low-memory decoder (rejected for v0.1.0: more code than the measured objects need).
**Consequences:**
- The structural limits are part of the format version (§4.4).
- An object over the structural budget is a gap in both writer and reader, even under the 16Mi byte cap.

## D-040 — The gap rule reads conservatively; the writer records the proxy inventory outcome (2026-12-02, sub-phase 4c.3) — author rulings R20–R22, inventory record decided by the owner 2026-12-02 (Codex consulted)
**Context:** Building `bundle analyze` (4c.3) showed inputs §3.3's list did not name: format-0 bundles, clipped or partial metadata, malformed recorded reports, and a proxy inventory that a successful run never recorded. Codex reviews ([`4c.3-codex.md`](phases/phase-4c/reviews/4c.3-codex.md) to r5) found hand-made or damaged bundles that reached exit 0 through them.
**Decision:**
- Every case in the new §3.3 bullets is a gap: lost or unreliable metadata, payloads and recorded reports never read as clean (R20, R21).
- The writer records `proxyInventory {status, replicas}` in the manifest on success too (kgwbundle `v0.2.1`); a format-1 manifest without a valid outcome is a gap. A recorded `{ok, 0}` is the successful empty list, not a gap (R22, owner).
- A negative omission or member-limit counter makes the manifest invalid (R3). A negative, absent or null inventory `replicas` makes the inventory outcome invalid, which is a gap in a readable archive.
**Alternatives:** Keep §3.3's list as written (rejected: a damaged bundle could exit 0). Treat a missing inventory record as success by convention (rejected by the owner: Snellius would need the same unwritten rule).
**Consequences:**
- Exit 2 is more frequent; exit 0 stays rare and strong.
- kgwctl v0.2.x writes `proxyInventory`; kgwctl v0.1.x bundles are format 0 and unaffected.
- Snellius bundle mode reads the same fields through kgwbundle `v0.2.1`.

## D-041 — 4c.4 ships the offline framework on Snellius v0.10.0; kgwbundle v0.3.0 carries writer fields 1, 2, 5 and 6 (2026-12-04, Phase 4c) — decided by the owner 2026-12-04 (Snellius D-157, kgwctl#24)
**Context:** Snellius `v0.10.0` decides only KGWUI-005 and the controller case of KGWUI-021 offline (Snellius D-157). Every other check reads "could not check" on a bundle, so the 4c.4 acceptance cases for 004, 023, 024, version skew and their parity cannot pass on that tag. kgwctl#24 lists six writer fields that unlock Snellius's later promotion minors.
**Decision:**
- 4c.4 ships the framework on Snellius `v0.10.0`: offline coverage, separate recorded and recomputed findings, differences, and the KGWUI-005 "cleared offline" case.
- The acceptance cases for 004, 023, 024, version skew and their parity move to a later sub-phase that follows Snellius's promotion minors.
- kgwbundle `v0.3.0` (additive, format 1) carries kgwctl#24 fields 1 (list outcomes), 2 (read windows), 5 (`compare {key, reason}` per recorded finding) and 6 (`DecodeCheckFindings`), plus field 4 (install completeness: the detection outcome and every install found), added by the owner the same day after Snellius corrected that every promotion needs it. Fields 1 and 2 are the list accounting and observation times design §5.2 already deferred to 4c.4. Field 3 (redaction provenance) follows in the later sub-phase; with v0.3.0 Snellius can promote 024 and the proxy case of 021, while 023 and 004 wait for field 3.
- "changed" compares severity and the reason token only; facts are shown, not compared (owner-confirmed with Snellius).
**Alternatives:** Wait for the promotion minors before 4c.4 (rejected: the framework and the 005 case are useful now). All six fields at once (rejected: field 3 needs its own redaction design). Fields 1, 2, 5 and 6 only (rejected: no Snellius promotion is possible without field 4).
**Consequences:**
- Most offline checks read "could not check" in 4c.4, which is a gap; exit 2 stays common for offline recompute until the promotions land.
- The 4c.4 design and plan need an amendment before implementation.

## D-042 — Sub-phase 4c.5 writes the kgwctl#24 fields; field 3 as a writer guarantee (2026-12-09, Phase 4c) — ACCEPTED by the owner 2026-12-10
**Context:** The owner asked for the kgwctl#24 design while 4c.4 waits on Snellius `v0.10.0` (relayed by the program session, 2026-12-09). Writing the fields does not need that tag, except field 5. The Snellius session also found that redaction turns `automountServiceAccountToken: false` into a string (2026-12-04) and asked for exact number decoding and a writer fidelity test.
**Proposal (design §14, plan Tasks 14–20):**
- A new planned sub-phase 4c.5 for the writer fields; 4c.4 keeps its number and scope (D-041).
- kgwbundle `v0.3.0` carries fields 1, 2, 4, 5, 6 as D-041 says, plus field 3 as a writer guarantee scoped to `metadata.labels`: every rule that can rewrite a label value leaves the marker, and label keys stay; the manifest states it (`labels-marked`). Each new fact counts only with its guarantee in `Manifest.Guarantees`.
- A list outcome is the writer's claim; a reader proves a population only by decoding the list's committed members and finding exactly `written` objects of the right kind and domain. An empty custom-resource list never proves its domain empty (r12).
- Redaction keeps booleans under credential-named keys (O7, fixes the `automountServiceAccountToken` bug); numbers and header-pair values stay masked.
- The numeric contract is stated (a bundle holds a JSON round trip of client-go's decoding, as a live read does); exact-number decoding is deferred (no kgwctl path writes such a value; offline analysis trusts a bundle a supported kgwctl wrote, Snellius D-161 amending D-159).
- Field 4 records detection facts; whether they prove an install's assignment offline is Snellius's rule (r9).
- The list and read-window seam is internal; `pkg/bundle` does not change, so downstream items stay unknown for both.
**Alternatives:** keep the writer accounting inside 4c.4 (rejected: it would wait on the Snellius tag for no reason); a per-file locator of rewritten labels (rejected: new user data in `redactions.json`, and the marker already identifies a rewrite); exempt only `automountServiceAccountToken` (rejected: other boolean fields under credential-like keys break the same way); strings-only redaction (rejected in r2: a numeric credential is masked today, Codex review P1 #3); a public `pkg/bundle` seam (rejected in r2: it breaks unkeyed `Source` literals and lets downstream code certify lists).
**Consequences:** with kgwbundle `v0.3.0`, Snellius can start its promotion minors for 023, 004, 024 and the proxy case of 021. Most of the writer collectors change (Task 17 exceeds the 5-file guardrail).
**Owner decisions (2026-12-10, design §14.12):** 4c.5 is its own sub-phase (O6). The O7 rule as proposed, with no `v0.2.x` patch; the fix ships in the next kgwctl minor. Field 3 ships in `v0.3.0`, and kgwctl first writes the fields in its next minor with 4c.4 (O8). The round-13 EndpointSlice-from-a-CRD finding is rejected under Snellius D-161: a finding about bundle input counts only when a supported kgwctl can write that input. Exact-number decoding stays deferred. Task 17 is approved above the guardrail. Integrity of a bundle (a checksum or signature in the manifest) is kgwctl's job under D-161, but the owner has not asked for it; it is a candidate, not planned.
**Owner decision (2026-12-12, O7a, design §14.5):** a short reviewed list of per-kind field paths keeps typed values that hold no secret (projected token `expirationSeconds`, Secret-volume modes, resource quantities), after an end-to-end check found Snellius rejecting every Pod; a general numbers rule was rejected because it can keep a numeric credential below a credential-named object (Codex consult, `.agents-tmp/redaction-consult-codex.md`). The writer fidelity test asserts on the archive and on Snellius's typed check. No `v0.2.x` patch (owner, 2026-12-14): both redaction fixes and the detection-timeout fix ship in the next kgwctl minor.
**Owner decision (2026-12-12, O14):** option 1. The check report records `producer.module`, `producer.registry` and each install's `uid` (4c.5 Task 19a, before the kgwbundle `v0.3.0` tag), so a 4c.4 "cleared offline" needs a stock build and the same Deployment. A bundle from a build that passes its own registry (for example a downstream vendor build) never clears offline until Snellius offers an archive-only pack contract.

## D-043 — 4c.4 runs Snellius v0.10.0 offline in `bundle analyze`; offline gaps and recomputed findings join the exit rule (2026-12-10, Phase 4c) — ACCEPTED by the owner 2026-12-14 (r8, with O9–O13)
**Context:** D-041 narrowed 4c.4 to the offline framework on Snellius `v0.10.0`, which decides only KGWUI-005 and the controller case of KGWUI-021 offline, and said the 4c.4 design and plan need an amendment. Snellius `v0.10.0` is tagged; its API was read from the module and the planned call chain was run on every conformance fixture. The Codex review ([`4c.4-design-codex.md`](phases/phase-4c/reviews/4c.4-design-codex.md)) found 11 items, all taken in r2.
**Proposal (design §15, plan Tasks 21–25):**
- `bundle analyze` calls `frombundle.Input`, then `offline.Run` with the stock registry (`extension.New()`: Snellius's built-ins and the kgateway pack), never the registry of the CLI that embeds kgwctl (r6). No downstream callback (detector, check, process source, proxy stats, scope, verifier, authorizer) reaches the offline run; the stock controller 021 keeps `process.Kube`. An install that only a downstream detector finds is not detected offline and reads as a selection gap. `Now` is the capture end. Recorded findings are flattened from the report the 4c.3 view already decodes; an `unusable` comparison key becomes a token that never parses as a key, so it is `undecided-offline` and never takes the legacy match. `offline.Compare` runs only when the recorded report is usable.
- The envelope gains `recomputed` and `differences` (additive, `v1alpha2`); recomputed findings carry the `check` evidence projection and never join the recorded list. `notEvaluated` keeps its meaning: `offline-branches-unsupported` replaces `offline-checks` once the run ran.
- kgwctl names its evaluated offline branches (005 not-ready, controller 021), pinned by a test and reviewed on each Snellius bump.
- Selection coverage is a count: the result must hold as many installs that decided both evaluated branches as the manifest selected, since `v0.10.0` decides only installs named in `Input.Installs`. Fewer is a gap, so zero results, or two selections with one decided result, never exits 0. Selection is shown as the capture-time fact (the manifest's selected installs and their `Found` entries), never as a label on a result install (r6). A competitor that could not check is shown without a gap.
- A recorded finding clears offline only when the stock build wrote the report and the subject is the same object (r7, r8, proposed with O14). 4c.5 (Task 19a, before the kgwbundle `v0.3.0` tag) adds to the check report `producer.module` (`debug.BuildInfo.Main.Path`), `producer.registry` (`stock`, or `custom` when `cli.WithRegistry` was used) and each install's controller Deployment `uid`, all decoded leniently (missing → `unknown`). `cleared-offline` stays only for kgwctl's module, `registry: stock` and an install `uid` equal to the archived controller copy's UID, the copy Snellius assessed. Otherwise, format-0 and `v0.2.x` reports included, kgwctl shows it as `undecided-offline` with a `reason`. Today's producer records only a version string a downstream build sets freely, and the recorded finding names its subject without a UID (Snellius `objects.Ref`, `pkg/objects/objects.go:18-23`), so a same-name replacement has the same key.
- Exit codes: row 2 also counts recomputed warning and error findings; row 3 also counts offline gaps (the run failed, a selection shortfall, any bundle-adapter rejection in `Input.Rejections`). Rejections that the run makes itself are shown as notes; when they block an evaluated branch, the shortfall counts it. Precedence against 4c.3: 1 stays 1, 2 can become 1, 0 can become 1 or 2, nothing becomes 0. A recorded finding the run clears still counts. On today's corpus only `writer/downstream-collector` changes (0 → 2).
- **This supersedes D-041's rule that every check reading "could not check" is a gap**, for the branches `v0.10.0` cannot decide: they are shown, not gaps, so a clean capture can exit 0.
- An offline error or panic is a gap, never a crash.
- Prerequisite: the 4c.5 fix for numbers under a credential-named key (pending owner approval) gates the live acceptance and the release.
**Alternatives:** match Snellius's reason text to tell "never decides in this release" from "blocked" (rejected: the reasons are unexported text for people, `pkg/health/offline.go:51-59`, not a contract); make every could-not-check branch a gap, as D-041 said (rejected: every bundle would exit 2 on `v0.10.0`); count every rejection, run-generated ones included (rejected: `v0.10.0` exposes those only as untyped notes; it needs a typed Snellius API); pair selections to results by ID for coverage (rejected in r5: a downstream detector can set any ID, two installs can share one, and an inferred default ID can pair a selection with a competitor; a count is enough because `v0.10.0` decides only selected installs); pass the `check` registry, or a filtered copy of it (rejected in r5 and r6: a downstream process source can read the live cluster before the offline guards run, downstream detectors and checks are callbacks too, and the `v0.10.0` API cannot separate a pack's hooks); label result installs selected from `Found` IDs (rejected in r6: the result does not say which Deployment an install is, so a label can be wrong); decide clearance from the producer version string or from an unknown collector in the manifest (rejected in r7: a downstream build sets the version freely and can add only registry hooks); never clear offline (rejected in r7: the D-041 cleared-005 case could not pass); let `cleared-offline` lower the exit code (rejected: the capture-time finding was real, and a recompute is not a recapture); call every finding `new-offline` when the recorded report is unusable (rejected: misleading; the recorded report gap already says why); reuse the `offline-checks` token with a narrower meaning (rejected: a meaning change inside `v1alpha2`); a flag to skip the recompute (rejected: within the §15.8 budget).
**Consequences:**
- A bundle whose manifest records a collector Snellius does not know always has an offline gap on `v0.10.0` (Snellius design §6.4.3), until Snellius narrows that rule (its D-160 candidate 2).
- An `unusable` recorded finding and its decided twin show twice (`undecided-offline` and `new-offline`) until Snellius adds an explicit state to `offline.Recorded`.
- Archives written before the 4c.5 number fix can show offline gaps when a Pod or Deployment has a projected token volume.
- kgwctl's next minor ships 4c.4 with the 4c.5 fields (O8), after the number fix and kgwbundle `v0.3.0` tagged and pinned.
- Tasks 22 and 24 exceed the 5-file guardrail; approving D-043 covers that.
- Open for the owner: O9–O14 (design §15.11). O13 (r6): offline recompute in a downstream build covers only stock kgateway installs, and clears nothing it recorded. O14 (r7, r8): the 4c.5 producer fields and install UID that limit clearance to stock builds and the same object (plan Task 19a); a writer change outside the approved 4c.5 scope.

## D-044 — The recorded-report memory guard is 448 MiB (2026-12-21, Phase 4c) — decided by the owner 2026-12-21
**Context:** `TestRecordedMemory` (`internal/bundleview`) measures the peak heap of the report-reading step of `bundle analyze` on a check report at the shared JSON limits (64 MB). Its 320 MiB bound was copied from kgwbundle's bound for one JSON decode. The step now does more: kgwbundle `v0.3.0`'s shared `DecodeCheck` (the producer pass, a shape check, compare keys) and the fields 4c.5 keeps. Its largest shape peaks at 331–385 MiB on Go 1.26.0 (the `go.mod` version CI uses) and at 268 MiB on Go 1.27.5; `v0.2.0` peaked at about 220 MiB on Go 1.26.0. The whole-command budget (design §15.8) is 512 MiB, and `TestBundleAnalyzeMemory` peaks at 276 MiB in CI.
**Decision:** the guard is 448 MiB, still under the 512 MiB budget of the whole command. It stays a regression guard, not a target.
**Alternatives:** cut the memory first in kgwbundle (one decode of the member, sized slices; a trial saved little on Go 1.26.0) before releasing (rejected for this release: follow-up work); build CI with Go 1.27 (rejected: hides the cost for builds with Go 1.26).
**Consequences:** reducing the decode's memory in kgwbundle is a tracked follow-up; the local trial is on kgwbundle branch `duncandoyle/checkOnce`.

## D-045 — The bundle command tests run in their own test package (2026-12-22, Phase 4c) — decided by the owner 2026-12-22
**Context:** CI stopped the `internal/app` tests at Go's 10-minute limit per test binary. Nothing hung: the tests run one at a time, and Phase 4c grew the package from 329 s to 469 s under `-race` locally (about 600 s on CI). New tests add 114 s, and the `bundle analyze` tests are 27 s slower because they now run the offline recompute.
**Decision:** the bundle command tests move to `internal/app/bundlecmd` (package `bundlecmd_test`), with their own `TestMain` and envtest. Helpers both packages use live in `internal/app/apptest`. The test hooks move from `export_test.go` to `internal/app/testhooks.go`, so the second package can use them. After the split: `internal/app` 201 s, `internal/app/bundlecmd` 277 s, locally under `-race`.
**Alternatives:** raise `-timeout` (rejected: hides the growth); move only the `bundle analyze` tests that need no cluster and shorten one 20 s wait (rejected: about 70 s of headroom on CI).
**Consequences:** the test hooks are built into the binary as exported names in `internal/app`; Go's `internal/` rule keeps them out of other modules, and `pkg/cli` does not change. New bundle command tests go in `internal/app/bundlecmd`.

## D-046 — `bundle analyze` reads xdsview's lost-listener-list field; v0.3.0 needs xdsview v0.10.0 (2026-12-22, Phase 4c) — decided by the owner 2026-12-22
**Context:** `listenerFacts` (`internal/bundleview/proxies.go`) decides that a listener list was lost from the text of an xdsview warning and, as a fallback, from a partial section with no skipped listener. xdsview v0.10.0 adds `Coverage.SkippedListenersUnknown` for this case (xdsview#35). The fallback misses a list that could not be read in a section where single listeners were also skipped.
**Decision:** `listenerFacts` reads `Coverage.SkippedListenersUnknown` instead of the warning text and the fallback. kgwctl v0.3.0 is released only on the xdsview v0.10.0 tag; before it, the work builds against the xdsview `main` commit.
**Alternatives:** keep the workaround and read the field in a later version (rejected by the owner).
**Consequences:** the kgwctl v0.3.0 release follows the xdsview v0.10.0 release. The program's E16 (offline bundle analysis) records the dependency.
