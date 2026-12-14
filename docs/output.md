# Output schema

`describe`, `version`, `check`, `proxy routes` and `bundle analyze` print a versioned envelope with `-o json` or `-o yaml`. Tables and the default text layout are not a stable interface; the envelope is. `get -o yaml|json` is not wrapped: it prints a plain Kubernetes `v1` List of the matching objects.

## Envelope

```json
{"schemaVersion": "kgwctl.kgateway.dev/v1alpha2", "kind": "Describe", "item": { }}
```

| Field | Type | Meaning |
|---|---|---|
| `schemaVersion` | string | Schema version, currently `kgwctl.kgateway.dev/v1alpha2`. |
| `kind` | string | `Describe`, `Version`, `Check`, `ProxyRoutes`, `BundleManifest` or `BundleAnalysis`. |
| `item` | object | A `DescribeView`, a `VersionView`, a `Check`, a `ProxyRoutes`, a `BundleManifest` or a `BundleAnalysis`. |

## Conventions

- Field names are camelCase. Times are RFC3339 and nothing is relative to now, so there is no age field.
- A reference is always an object, never a string. `group` is `""` for the core group, except in `proxy routes`, where an empty `group` is omitted. `namespace` is absent only for cluster-scoped objects.
- `install` is `namespace/name` of the owning install, as in `get`.
- Optional fields are omitted when empty, not printed as null. Fields documented as always present are printed even when empty.
- Data goes to stdout and errors to stderr. Warnings never appear in JSON or YAML output, except the `warnings` of `proxy routes`.
- Exit codes: `get`, `describe` and `version` use `0` for success and `1` for any error. `check` uses `0` when no shown finding is an error or warning, `1` when one is (or on a usage error), and `2` when it could not check, as with no install found, or the report write returned an error. `proxy routes` uses `0` for success and `2` for any error, including a usage error. `bundle analyze` uses `0` for no finding and no gap, `1` for a finding, and `2` for a gap, an unreadable archive or a usage error (see [BundleAnalysis](#bundleanalysis)). Exit codes are the same in every output format.

## Stability

Adding a field is not a breaking change, so readers must ignore unknown fields. Renaming or removing a field, or changing its meaning, bumps `schemaVersion`.

`v1alpha2` replaces `v1alpha1` for every kind at once. Only `ProxyRoutes` changed shape; `Describe`, `Version`, `Check` and `BundleManifest` keep their fields, so their readers only change the version they accept. `BundleAnalysis` is a kind added in `v1alpha2`, so no reader of another kind changes.

## Describe

### DescribeView

| Field | Type | Meaning |
|---|---|---|
| `object` | ObjectInfo | The described object. |
| `spec` | SpecSummary | Typed spec summary; absent for kinds without one. |
| `conditions` | ConditionBlock[] | Status blocks: the object's own first, then one per listener, parent or ancestor entry. Always present. |
| `relations` | Relations | What the object relates to; absent for kinds that have none. |
| `incomplete` | Input[] | Inputs the install and relations depend on that are not `ok`: ownership inputs for an attributed kind, explore index inputs for a Gateway, ListenerSet or route. Absent when all are `ok`. |

### ObjectInfo

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | Object kind. |
| `group` | string | API group, `""` for the core group. |
| `namespace` | string | Absent for cluster-scoped objects. |
| `name` | string | Object name. |
| `install` | string | Owning install as `namespace/name`; absent when none owns the object or the kind is not attributed. |
| `installUnknown` | string | Why the owner could not be decided, as `namespaces: denied`. |
| `creationTimestamp` | string | RFC3339 creation time. |
| `generation` | integer | `metadata.generation`. |
| `observedGeneration` | integer | Observed generation of the object's status, when it reports one. |

### SpecSummary

| Field | Type | Meaning |
|---|---|---|
| `class` | string | Gateway class name of a Gateway. |
| `addresses` | string[] | Requested Gateway addresses. |
| `parent` | ParentRef | Parent Gateway of a ListenerSet. |
| `hostnames` | string[] | HTTPRoute hostnames. |
| `listeners` | ListenerSpec[] | Listeners of a Gateway or ListenerSet. |
| `rules` | RuleSpec[] | HTTPRoute rules. |

### ListenerSpec

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Listener name. |
| `port` | integer | Listener port. |
| `protocol` | string | Listener protocol. |
| `hostname` | string | Listener hostname. |
| `tlsMode` | string | TLS mode; absent without a TLS block. |
| `allowedRoutes` | AllowedRoutes | Which routes may attach, with defaults applied. |

### AllowedRoutes

| Field | Type | Meaning |
|---|---|---|
| `from` | string | `Same`, `All` or `Selector`. |
| `selector` | string | Namespace selector when `from` is `Selector`. |
| `kinds` | GroupKind[] | Allowed route kinds as written; absent when the spec sets no explicit restriction. The protocol's default kinds still apply. |

### GroupKind

| Field | Type | Meaning |
|---|---|---|
| `group` | string | API group. |
| `kind` | string | Kind. |

### RuleSpec

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Rule name, when set. |
| `matches` | MatchSpec[] | Rule matches. |
| `filters` | FilterSpec[] | Rule filters. |
| `backendRefs` | BackendRefSpec[] | Backends, or delegations to child routes. |

### MatchSpec

| Field | Type | Meaning |
|---|---|---|
| `path` | ValueMatch | Path match. |
| `headers` | KeyMatch[] | Header matches. |
| `queryParams` | KeyMatch[] | Query parameter matches. |
| `method` | string | HTTP method. |

### ValueMatch

| Field | Type | Meaning |
|---|---|---|
| `type` | string | Match type, as `PathPrefix`. |
| `value` | string | Value to match. |

### KeyMatch

| Field | Type | Meaning |
|---|---|---|
| `type` | string | Match type, as `Exact`. |
| `name` | string | Header or parameter name. |
| `value` | string | Value to match. |

### FilterSpec

| Field | Type | Meaning |
|---|---|---|
| `type` | string | Filter type. |
| `target` | Ref | Target of an `ExtensionRef` or `RequestMirror` filter. |

### BackendRefSpec

A backend carries the reference fields inline. A delegation has only `delegation`.

| Field | Type | Meaning |
|---|---|---|
| `group` | string | Backend group, `""` for the core group. |
| `kind` | string | Backend kind. |
| `namespace` | string | Backend namespace. |
| `name` | string | Backend name. |
| `port` | integer | Backend port. |
| `weight` | integer | Weight; absent when the spec leaves the default. |
| `delegation` | DelegationSpec | Set when the backendRef delegates to child routes. |

### DelegationSpec

| Field | Type | Meaning |
|---|---|---|
| `mode` | string | `name`, `wildcard` or `label`. |
| `namespace` | string | Child route namespace. |
| `name` | string | Child route name for mode `name`. |
| `label` | string | Label selector for mode `label`. |

### ConditionBlock

| Field | Type | Meaning |
|---|---|---|
| `scope` | string | `object`, `listener`, `parent` or `ancestor`. |
| `listener` | string | Listener name for scope `listener`. |
| `ref` | ParentRef | Parent or ancestor for those scopes. |
| `controller` | string | Controller that wrote the block. |
| `conditions` | ConditionRow[] | The block's conditions. Always present. |

### ConditionRow

| Field | Type | Meaning |
|---|---|---|
| `type` | string | Condition type. |
| `status` | string | `True`, `False` or `Unknown`. |
| `reason` | string | Condition reason. |
| `message` | string | Condition message. |
| `lastTransition` | string | RFC3339 time of the last transition. |
| `observedGeneration` | integer | Generation the condition was computed for. |
| `stale` | boolean | True when the condition is behind the object's generation. |

### Relations

Which fields are set depends on the kind: Gateways and ListenerSets fill the route fields, routes fill the parent and delegation fields, policies fill `ancestors`.

`resolved` is absent when relations are unknown, and `unknown` names the inputs that kept them from being computed. `resolved: false` means no owning install indexed the object, so only `declared` is filled.

Gateway relations list one row per parent link. `attachedRoutes`, `notAccepted` and `pending` therefore need not add up to the ROUTES count of `get`, but they agree on distinct routes. `notAccepted` is the rejected set that `get` counts.

| Field | Type | Meaning |
|---|---|---|
| `resolved` | boolean | Whether an owning install indexed the object. |
| `unknown` | string | The inputs that kept relations from being computed. |
| `parents` | ParentSummary[] | A route's parents. |
| `duplicateParents` | ParentRef[] | Parents the route lists more than once. |
| `attachedRoutes` | ListenerRoutes[] | Accepted routes, per listener. |
| `notAccepted` | RouteLink[] | Route links the install rejected. |
| `pending` | RouteLink[] | Links without a current status: pending, unwatched or declared. |
| `listenerSets` | Ref[] | ListenerSets attached to a Gateway. |
| `delegationParents` | Ref[] | Routes that delegate to this route. |
| `delegationChildren` | DelegationChild[] | Child routes this route delegates to. |
| `backends` | Backend[] | Backends the route sends or mirrors to. |
| `ancestors` | ParentSummary[] | A policy's ancestors. |
| `declared` | DeclaredRefs | References the spec makes, unresolved. |

### ParentSummary

| Field | Type | Meaning |
|---|---|---|
| `parent` | ParentRef | Parent or ancestor, with defaults applied. |
| `state` | string | `accepted`, `rejected`, `no status`, `stale`, `other`, `unwatched` or `declared`. |
| `reason` | string | Reason of the deciding condition. |
| `controller` | string | Controller of the deciding entry; for `other`, all writers, comma-separated. |

### ListenerRoutes

| Field | Type | Meaning |
|---|---|---|
| `parent` | Ref | The Gateway or ListenerSet. |
| `listener` | string | Listener name; absent when the listener is not known (no `sectionName` and no computed listener). |
| `routes` | Ref[] | Attached routes. Always present. |

### RouteLink

| Field | Type | Meaning |
|---|---|---|
| `route` | Ref | The route. |
| `parentRef` | ParentRef | The route's parentRef to the described object. |
| `attachment` | string | `accepted`, `not-accepted`, `pending`, `unwatched` or `declared`. |
| `condition` | Condition | The deciding condition, when there is one. |
| `pending` | string | Why the status is not current. |

### Condition

| Field | Type | Meaning |
|---|---|---|
| `type` | string | Condition type. |
| `status` | string | `True`, `False` or `Unknown`. |
| `reason` | string | Condition reason. |
| `message` | string | Condition message. |

### DelegationChild

A reference with one extra field.

| Field | Type | Meaning |
|---|---|---|
| `group` | string | Child route group. |
| `kind` | string | Child route kind. |
| `namespace` | string | Child route namespace. |
| `name` | string | Child route name. |
| `declared` | boolean | True for a candidate with no reported delegation edge. |

### Backend

A reference with one extra field.

| Field | Type | Meaning |
|---|---|---|
| `group` | string | Backend group, `""` for the core group. |
| `kind` | string | Backend kind. |
| `namespace` | string | Backend namespace. |
| `name` | string | Backend name. |
| `mirror` | boolean | True when the route mirrors to the backend. |

### DeclaredRefs

| Field | Type | Meaning |
|---|---|---|
| `parentRefs` | ParentRef[] | The spec's parentRefs. |
| `backendRefs` | Backend[] | The spec's backendRefs. |

### Ref

| Field | Type | Meaning |
|---|---|---|
| `group` | string | API group, `""` for the core group. |
| `kind` | string | Kind. |
| `namespace` | string | Absent only for cluster-scoped objects. |
| `name` | string | Name. |

### ParentRef

| Field | Type | Meaning |
|---|---|---|
| `group` | string | API group, `""` for the core group. |
| `kind` | string | Kind. |
| `namespace` | string | Namespace, with defaults applied. |
| `name` | string | Name. |
| `sectionName` | string | Listener name, when the ref targets one. |
| `port` | integer | Listener port, when the ref targets one. |

## Incomplete inputs

`incomplete` lists the cache inputs the output depends on that did not load. It is absent when every input is `ok`. In `version` it is a field of `VersionView`. Relations that depend on an input that is not `ok` are marked unknown, never empty.

### Input

| Field | Type | Meaning |
|---|---|---|
| `input` | string | Input name, as `httproutes.gateway.networking.k8s.io`, `pods` or `proxy pods`. |
| `state` | string | `loading`, `denied` or `failed`. |
| `reason` | string | The access error of a denied or failed input. |

## Version

### VersionView

| Field | Type | Meaning |
|---|---|---|
| `client` | BuildInfo | The kgwctl build. |
| `installs` | InstallVersion[] | Detected installs; absent for `--client` and when none is detected. |
| `installsUnknown` | string | The inputs that kept installs from being detected. |
| `gatewayAPICRDs` | CRDVersion | The Gateway API CRD bundle; absent for `--client`. |
| `incomplete` | Input[] | Inputs the output depends on that are not `ok`. |

### BuildInfo

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Binary name. |
| `version` | string | Client version. |
| `commit` | string | Build commit. |
| `goVersion` | string | Go version of the build. |

### InstallVersion

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Install ID. |
| `display` | string | Install display name. |
| `controller` | string | Controller version without `v`; `""` when unknown. |
| `replicas` | integer | Desired controller replicas; null when there is no Deployment. |
| `ready` | integer | Ready controller Pods; null when `readyUnknown` is set. |
| `readyUnknown` | string | Why `ready` is not known, as `pods: denied`. |
| `proxies` | ProxyVersion[] | One entry per Gateway and version; null when `proxiesUnknown` is set. |
| `proxiesUnknown` | string | The inputs that kept proxies from being read. |

### ProxyVersion

| Field | Type | Meaning |
|---|---|---|
| `gateway` | string | Gateway as `namespace/name`. |
| `version` | string | Proxy image tag without `v`; absent when unknown. |
| `pods` | integer | Proxy Pods on this version, possibly 0; absent when `unknown` is set. |
| `differsFromController` | boolean | True when the version is not the controller's. |
| `unknown` | string | Why the Gateway's proxies were not read. |

### CRDVersion

| Field | Type | Meaning |
|---|---|---|
| `bundleVersion` | string | Gateway API bundle version. |
| `channel` | string | `standard` or `experimental`. |
| `unknown` | string | Why the bundle is not known, as `denied`. |

## Check

`check` prints one report per selected install. With `-n`, findings on objects of other namespaces are dropped; findings without a namespace or in the install's own namespace (such as its controller) stay, since they affect every namespace, and `state` is still the engine's. Times are UTC.

Text from the cluster (finding message and detail, evidence, check error and detail, hold reason, input reason) is redacted: a URL becomes `scheme://<redacted>`, path included, since a `pods/proxy` path names the API server's namespace, Pod and port; the address of a network error (`dial tcp <redacted>:`) and a DNS error's resolver (`lookup x on <redacted>:`) go too. The API server's own host, from the kubeconfig, becomes `<apiserver>` wherever it appears as a whole name (`x509: certificate is valid for other, not <apiserver>`). `version` and `describe` redact `incomplete` with the URL and address rules only.

### Check

| Field | Type | Meaning |
|---|---|---|
| `context` | string | Kube context name. |
| `generatedAt` | string | RFC3339 time of the engine computation behind the report. |
| `installs` | InstallCheck[] | One entry per selected install, ordered by install ID. Always present, `[]` when none. |
| `incomplete` | Input[] | Inputs the report depends on that are not `ok`. Absent when all are `ok`. |
| `observation` | Observation | What `--live` saw during the run; absent without `--live`. |
| `producer` | Producer | The tool versions and build that wrote the report; set on `check/check.json` in a bundle only, absent from `check -o json`. |

### Producer

| Field | Type | Meaning |
|---|---|---|
| `kgwctl` | string | The kgwctl version; `unknown` when the build sets none. |
| `snellius` | string | The Snellius module version kgwctl is built with; `unknown` when the build has none or replaces the module with a local directory. |
| `module` | string | Main module path of the binary that wrote the report, such as `github.com/DuncanDoyle/kgwctl` or a downstream main's; `unknown` when the build has none. Readers of older reports see `unknown`. |
| `registry` | string | `stock`, or `custom` when the build passed its own registry (`cli.WithRegistry`). Readers of older reports see `unknown`. |

### InstallCheck

| Field | Type | Meaning |
|---|---|---|
| `install` | InstallRef | The install. |
| `state` | string | `error`, `warning`, `unknown` or `healthy`, as the engine rolled it up. |
| `counts` | Counts | Shown findings per severity. |
| `findings` | CheckFinding[] | Shown findings: errors, then warnings, then info, each in diagnosis order. Always present, `[]` when none. |
| `groups` | CheckGroup[] | Diagnosis groups with at least one shown finding. Always present, `[]` when none. |
| `checks` | CheckStatus[] | Every check of the install, ordered by name. Always present, `[]` when none. |

### InstallRef

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Install ID. |
| `namespace` | string | Namespace of the controller. |
| `name` | string | Name of the controller. |
| `version` | string | Controller version; absent when unknown. |
| `uid` | string | UID of the controller Deployment the check resolved; set on `check/check.json` in a bundle only, absent from `check -o json`. |

### Counts

| Field | Type | Meaning |
|---|---|---|
| `error` | integer | Shown findings with severity `error`. |
| `warning` | integer | Shown findings with severity `warning`. |
| `info` | integer | Shown findings with severity `info`. |

### CheckFinding

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Stable finding ID. |
| `code` | string | Finding code. Codes of vendor packs appear as they are. |
| `slug` | string | Short name of the code. |
| `severity` | string | `error`, `warning` or `info`. |
| `resource` | Ref | The object the finding is about; absent for install-level findings. |
| `message` | string | What is wrong. |
| `detail` | string | More context; absent when empty. |
| `since` | string | RFC3339 time the problem started, when known and earlier than the run started observing. A later time only says when kgwctl first looked, so it is left out. |
| `group` | string | ID of the diagnosis group the finding is in; absent when none. |
| `evidence` | object | Typed evidence with a `kind` tag, passed through from the engine; absent when none. |
| `nextSteps` | NextStep[] | Commands to learn more, with the kube context filled in; absent when none. |
| `fix` | Fix | The one change the evidence leaves, when there is one. |
| `compare` | Compare | Comparison key and reason, so offline analysis can match this finding with a recomputed one; absent when the engine gives none. |

### Compare

| Field | Type | Meaning |
|---|---|---|
| `key` | string | The engine's comparison key. The report passes through redaction, so a key can hold the redaction marker. |
| `reason` | string | The engine's reason token. |

### CheckGroup

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Group ID. |
| `cause` | Ref | The object the group's findings share as cause; absent when the engine names none. |
| `findings` | string[] | IDs of the shown findings in the group. |

### NextStep

| Field | Type | Meaning |
|---|---|---|
| `description` | string | What the command shows. |
| `command` | string | Shell command, with `--context` filled in for kubectl. |
| `note` | string | Caution about the command's output; absent when empty. |

### Fix

| Field | Type | Meaning |
|---|---|---|
| `title` | string | What the change does. |
| `target` | Ref | The object to create, or to change at `path`. |
| `create` | boolean | True when `target` is a new object; absent (false) otherwise. |
| `path` | string | Field path of the fragment in `target`; absent for a new object. |
| `yaml` | string | The object or fragment. |
| `basis` | string | Why this is the fix. |

### CheckStatus

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Check name. |
| `ok` | boolean | The check ran: it collected its input. Not that it found nothing; findings are not linked to checks. Always present. |
| `pending` | boolean | Not `ok` only because objects are still being processed. Always present. |
| `unavailable` | string | Why an optional input is missing: `off`, `denied`, `failing`, `not-on-version` or `not-observed`; always present, `""` when available. |
| `error` | string | Why the check could not collect its input; absent when empty. |
| `detail` | string | Extra context of an `ok` check, such as what it could not look at; absent when empty. |
| `hold` | Hold | Set while the check is still deciding on some items. |

A check is still deciding when `pending` is true or it has a `hold`. Otherwise it was not checked when `unavailable` is set, or when `ok` is false and `error` is set. It ran when `ok` is true and `unavailable` is empty; one that ran with a `detail` other than its hold reason ran with partial coverage, held or not.

### Hold

| Field | Type | Meaning |
|---|---|---|
| `until` | string | RFC3339 time of the earliest decision. |
| `count` | integer | Held items, in the unit of the check's finding. |
| `reason` | string | Why the items are held. |

### Observation

| Field | Type | Meaning |
|---|---|---|
| `startedAt` | string | RFC3339 time tracking starts: the model the first read of the cluster ended with. Changes while inputs were still arriving are not tracked. |
| `endedAt` | string | RFC3339 end of the run. |
| `stopReason` | string | `timeout` or `interrupted`. |
| `observed` | ObservedFinding[] | Findings with a transition during the run: still present, cleared, or no longer observed. |

### ObservedFinding

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Finding ID. |
| `install` | string | ID of the install that raised it; two installs can raise the same finding ID. |
| `code` | string | Finding code. |
| `severity` | string | Latest severity. |
| `resource` | Ref | The object the finding is about. |
| `message` | string | Latest message. |
| `detail` | string | Latest detail, absent when empty. A change in detail under the same ID (such as 013 going from a missing Service to a missing port) is a transition. |
| `firstSeen` | string | RFC3339 time first seen. |
| `clearedAt` | string | RFC3339 time it cleared: every check that ran at any time while it was present (holding or pending included) decided (ran, neither pending nor holding) without it. Absent while present or no longer observed. |
| `lostAt` | string | RFC3339 time it disappeared while such a check did not decide (denied, failing, pending, holding). kgwctl lost sight of it: its state is unknown, not cleared. Absent otherwise; at most one of `clearedAt` and `lostAt` is set. A lost finding that comes back drops `lostAt`; one whose checks run again without it gets `clearedAt` then. |
| `severities` | SeverityAt[] | Severity changes, oldest first. |
| `evidence` | object | The latest evidence while the finding was present, as in Finding. |
| `nextSteps` | NextStep[] | The latest next steps while the finding was present. |
| `fix` | Fix | The latest fix while the finding was present. |

### SeverityAt

| Field | Type | Meaning |
|---|---|---|
| `severity` | string | Severity from `at` on. |
| `at` | string | RFC3339 time. |

## ProxyRoutes

`proxy routes -o json|yaml` prints one document with `kind: ProxyRoutes`. Unlike the other commands, it carries its warnings in the document (`warnings`), so a partial result never looks complete. Errors exit `2` and print nothing to stdout. Valid JSON that is not an object with a `configs` array exits `2` with "not an Envoy config dump (no configs array)"; `{"configs":[]}` is an empty proxy.

The item is kgwctl's own view of the dump, built with [xdsview](https://github.com/DuncanDoyle/xdsview): the listener tree, each route's runtime filter chain, and where each piece came from. It is a presentation of the dump, not a join model: it holds no claim ID and no module name, and two documents never join on it (D-033, D-034).

- **IDs.** Listeners, filter chains, filter slots, virtual hosts and routes carry an `id`, such as `L0/C0/N0/RC/V1/R0`. An `id` is valid only within one document. The same dump read by the same kgwctl gives the same IDs, but a listener or route added beside another can shift them, so never store them across dumps. A route config that two HCMs use appears under each, with its own `id` per use; `sourcePath` is equal across the uses, which tells them apart from different routes.
- **Certainty.** `unknown`, `ambiguous`, `inferred` (read from a name or a table) or `exact` (read from metadata).
- **Resolutions.** Where several attributions compete (a listener's port, a Gateway, a hostname, an extension, a backend), a field holds `{certainty, candidates}`: the distinct candidates at the highest certainty. `ambiguous` with two or more candidates means they disagree.
- **Policies.** A policy record sits on the level it was recorded at: `listener.policies`, `hcm.routeConfig.policies`, `virtualHost.policies` and `route.policies`, each naming its `level`. kgwctl never copies records down, merges them or says which level wins. A filter's `policies` are the records a link places on that filter for that route.
- **No raw config.** The dump's own `typedConfig`, `typedPerFilterConfig` and `metadata` are left out; `proxy dump` gives the dump unchanged. What they decide is here in typed form: each filter's `state`, `level`, `perFilterType` and `configSource`, and the policy records. Route header operations stay, as in the text, so check the output before you share it.
- **`configSource`** on a network filter, HTTP filter or chain entry: absent for inline config; `ecds` or `ecdsDefault` when the ECDS config was resolved; `unresolved` when the filter uses discovery and its config could not be established for this occurrence: missing from the dump, present but ambiguous, or any network filter with discovery. An unresolved network filter may itself be an HCM, so its chain's HTTP filters are unknown. `runs` and `state` come from xdsview and do not follow from `configSource`: an unresolved filter the HCM disables is still `runs: no`.
- **Warnings.** `warnings` is one list: every parser warning of the whole dump, then every provenance warning, each once. The text prints the same list once, after the tree.
- **Selection strategy.** `--select` decides which routes `--route` matches; each value adds one kind of evidence to the one before it. `exact` matches only routes whose one reading is `exact` (with kgateway, from route metadata); with `--rule`, the rule and match indices must both be known (not `-1`) and exact too. A route `strict` would match on a weaker reading goes to `selection.inferred`. `strict`, the default, matches routes whose one reading matches `--route` and `--rule`. A route that only the cluster's HTTPRoutes narrowed to that reading stays in `selection.ambiguous`: Envoy can still serve the route of a deleted HTTPRoute whose name collides with a live one. `known` also matches such a route and marks it `chosenBy: known`, in `selection.routes` and in its `origin`. Without `--route` the strategy changes nothing. `--select known` with `--file` is a usage error, since a file has no cluster HTTPRoutes (D-032). With `--route`, `selection.knownHTTPRoutes` says whether the cluster's HTTPRoutes were listed, so a result made without them is visible in the document. Without `--route` there is no `selection`: a failed list shows only as a warning on stderr, and the document looks like one where the list narrowed nothing.

### ProxyRoutes

| Field | Type | Meaning |
|---|---|---|
| `source` | ProxySource | Where the config dump came from. |
| `capture` | string | `complete` for a live capture, `unverified` with `--file`. Only a complete capture can report a missing route config. |
| `listeners` | Listener[] | The listener tree. Always present; `[]` when `--route` left nothing. Under `--route`, pruned to the matched routes; a listener that is not active, or has an update warming, draining or rejected, stays. |
| `sections` | Section[] | Each config dump section, in dump order. Always present. |
| `selection` | Selection | With `--route` only. Describes the whole dump, not only `listeners`. |
| `warnings` | Warning[] | Every parser and provenance warning of the whole dump, once. Absent when none. |

### ProxySource

Live, `gateway`, `pod` and `capturedAt` are set. With `--file`, `file` is set, and `gateway` only when `--gateway` named it.

| Field | Type | Meaning |
|---|---|---|
| `gateway` | Ref | The Gateway, with `group: gateway.networking.k8s.io`. |
| `pod` | Ref | The proxy Pod the dump was read from, `kind: Pod`. Live only. |
| `capturedAt` | string | RFC3339 UTC time of the capture. Live only. |
| `file` | string | The path as given to `--file`. |

### Ref (proxy routes)

| Field | Type | Meaning |
|---|---|---|
| `group` | string | API group; absent for the core group. |
| `kind` | string | Object kind. |
| `namespace` | string | Namespace. |
| `name` | string | Name. |

### Resolution

| Field | Type | Meaning |
|---|---|---|
| `certainty` | string | The resolved certainty; `ambiguous` when candidates disagree. |
| `candidates` | array | The distinct candidates at the highest certainty. |

### Listener

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID. |
| `name` | string | Envoy listener name. |
| `address` | string | Listen address, such as `:::8080`. |
| `static` | boolean | A bootstrap listener. The text marks it `static`. |
| `state` | ListenerState | The version shown and the last error. |
| `port` | Resolution of ListenerPort | The Gateway listener its name reads as. Absent without a claim. |
| `gateway` | Resolution of Ref | The Gateway a claim names. Absent without a claim; the Gateway given to kgwctl is in `source`. |
| `policies` | Policy[] | Records at level `listener`. |
| `filterChains` | FilterChain[] | The filter chains. |

### ListenerState

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `active`, `warming`, `draining` or `rejected`. |
| `updating` | boolean | Active, with a newer version warming. |
| `draining` | boolean | Active, with an older version draining. |
| `lastUpdated` | string | As Envoy writes it. |
| `error` | object | The last rejected update: `details` and `lastAttempt`. |
| `details` | string | Envoy's error text. |
| `lastAttempt` | string | When Envoy tried the update. |

### ListenerPort

| Field | Type | Meaning |
|---|---|---|
| `port` | integer | A port read from a name. |
| `section` | string | A listener (section) name read from a name. |

### FilterChain

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID. |
| `name` | string | Filter chain name. |
| `default` | boolean | The listener's default filter chain. |
| `tls` | object | `sniHosts`, the server names the chain matches. |
| `sniHosts` | string[] | SNI host names. |
| `networkFilters` | NetworkFilter[] | Every network filter in order, the HCM included. |
| `hcm` | HCM | The HTTP connection manager; absent when the chain has none or it could not be read. |

### NetworkFilter

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID; an HCM has its network filter's ID. |
| `name` | string | Filter name. |
| `type` | string | `@type` of its config. |
| `configSource` | string | See `configSource` above. |

### HCM

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID. |
| `routeConfig` | RouteConfig | Its use of a route configuration. |
| `httpFilters` | HTTPFilter[] | The HTTP filters in order. |
| `upstreamFilters` | HTTPFilter[] | The router's upstream filters. |
| `defaultChain` | Filter[] | Only when no route config joined: the chain the HCM default would run. |
| `virtualHosts` | VirtualHost[] | Always present; `[]` when `--route` pruned them all. |

### RouteConfig

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Route config name. |
| `source` | string | The route config source ID, such as `RD3`, when joined. Equal across the HCMs that share it; two sources with one name have different IDs. Sources no HCM joined are not in the document. |
| `state` | string | `found`, `missing`, `ambiguous` or `unknown`. |
| `kind` | string | `dynamic`, `static` or `inline`, when joined. |
| `scopedRoutes` | boolean | Routes come from scoped routes, which are not read. |
| `policies` | Policy[] | Records at level `routeConfig`, on the joined source. |

### HTTPFilter

| Field | Type | Meaning |
|---|---|---|
| `slot` | string | Occurrence ID of the filter slot. |
| `name` | string | Filter name. |
| `type` | string | `@type` of its config. |
| `disabled` | boolean | Disabled in the HCM, enabled per route. |
| `configSource` | string | See `configSource` above. |
| `extension` | Resolution of Extension | What defines the filter. |

### Extension

| Field | Type | Meaning |
|---|---|---|
| `ref` | Ref | The object that defines the filter, such as a GatewayExtension. |
| `filterKind` | string | Envoy filter kind from its type, such as `ext_authz`. |
| `helper` | boolean | Control-plane plumbing, not a policy. |

### VirtualHost

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID. |
| `sourcePath` | string | Its place in its route config source; equal across uses of one source. |
| `name` | string | Virtual host name. |
| `domains` | string[] | Domains. |
| `host` | Resolution of string | The hostname its name reads as. |
| `port` | Resolution of ListenerPort | The Gateway listener its name reads as, when claimed. |
| `policies` | Policy[] | Records at level `virtualHost`. |
| `routes` | Route[] | The routes. |

### Route

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID. |
| `sourcePath` | string | Its place in its route config source. |
| `name` | string | Envoy route name. |
| `match` | Match | What traffic it matches. |
| `origin` | Origin | The HTTPRoute, rule and match it came from. |
| `filters` | Filter[] | Its runtime filter chain. |
| `chainConditional` | boolean | A weighted backend's own per-filter config may change the chain. |
| `policies` | Policy[] | Records at level `route`. |
| `action` | Action | What it does with a request. |
| `backend` | Backend | Its cluster and the backend behind it. |
| `weightedBackends` | WeightedBackend[] | A traffic split. |
| `mirrors` | Mirror[] | Mirror clusters. |
| `rewrite` | object | Path rewrite: `regexPattern`, `substitution`, `prefix`. |
| `substitution` | string | Regex rewrite substitution. |
| `requestHeadersToAdd` | Header[] | Request headers it adds: `key`, `value`. |
| `responseHeadersToAdd` | Header[] | Response headers it adds. |
| `responseHeadersToRemove` | string[] | Response headers it removes. |
| `key` | string | Header name. |
| `value` | string | Header value, or the value a header or query condition compares with. |

### Match

| Field | Type | Meaning |
|---|---|---|
| `prefix` | string | Path prefix. |
| `pathSeparatedPrefix` | string | Path prefix on segment boundaries. |
| `path` | string | Exact path. |
| `regex` | string | Path regex. |
| `connect` | boolean | CONNECT requests. |
| `caseSensitive` | boolean | As the dump sets it; Envoy's default is true. |
| `headers` | object[] | `name`, `value`, `kind`, `ignoreCase`, `invert`, `missingAsEmpty`. |
| `queryParams` | object[] | `name`, `value`, `kind`, `ignoreCase`. |
| `unparsed` | string[] | Match fields kgwctl does not model; the route matches less than the rest says. |
| `kind` | string | `exact`, `prefix`, `suffix`, `contains`, `regex`, `present`, `absent`, `range`, `custom` or `anyValue`. |
| `ignoreCase` | boolean | Case-insensitive. |
| `invert` | boolean | Inverted match. |
| `missingAsEmpty` | boolean | A missing header counts as empty. |

### Origin

| Field | Type | Meaning |
|---|---|---|
| `certainty` | string | The route's resolved certainty. A chosen route stays `ambiguous`: the cluster's HTTPRoutes never raise certainty. |
| `complete` | boolean | The readings name every possible source. |
| `narrowed` | boolean | The cluster's HTTPRoutes set a reading aside. |
| `chosenBy` | string | `known` for a route `--select known` chose; absent otherwise. |
| `readings` | Reading[] | Every reading at the highest certainty, set-aside ones included. |

### Reading

| Field | Type | Meaning |
|---|---|---|
| `route` | Ref | The HTTPRoute. |
| `ruleIndex` | integer | Rule index; `-1` when unknown. |
| `ruleName` | string | Rule name, when the rule has one. |
| `matchIndex` | integer | Match index; `-1` when unknown. |
| `certainty` | string | The reading's certainty. |
| `indexCertainty` | string | The certainty of the indices, only when it differs. |
| `incomplete` | boolean | The route name is outside the expected format, so the readings may miss its source. |
| `notInCluster` | boolean | The HTTPRoute is not in the cluster, so the reading was set aside. |

The text output marks an incomplete reading with `(incomplete)`, after any certainty: on a route row with one reading and in the lists of routes not matched. A route row with several readings, or one chosen by `--select known`, does not show it; JSON always does.

### Filter

One entry per HCM filter, in HCM order. Request order is the entries whose `runs` and `request` are not `no`; response order is the reverse of those whose `runs` and `response` are not `no`.

| Field | Type | Meaning |
|---|---|---|
| `slot` | string | The HCM filter's `slot`. |
| `name` | string | Filter name. |
| `type` | string | `@type` of the filter. |
| `runs` | string | `yes`, `no` or `unknown`. |
| `state` | string | `on`, `off`, `enabled`, `disabled`, `unknown` or `unresolved`. |
| `level` | string | Where the deciding per-filter config sits: `route`, `virtualHost` or `routeConfig`; absent for the HCM default. |
| `perFilterType` | string | `@type` of the deciding per-filter config. |
| `request` | string | Has a request side: `yes`, `no` or `unknown`. |
| `response` | string | Has a response side: `yes`, `no` or `unknown`. |
| `wrapper` | string | `composite` or `extensionWithMatcher`. |
| `conditional` | boolean | A matcher decides at runtime. |
| `configSource` | string | See `configSource` above. |
| `extension` | Resolution of Extension | What defines the filter. |
| `policies` | Policy[] | Records linked to this filter for this route; the certainty is the lower of the record's and the link's. |

### Policy

| Field | Type | Meaning |
|---|---|---|
| `policy` | Ref | The policy object. |
| `field` | string | The policy field, such as `extAuth`. |
| `level` | string | `listener`, `routeConfig`, `virtualHost` or `route`. |
| `certainty` | string | Certainty of the record, or of the link for a filter's policies. |

### Action

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | `route`, `redirect`, `directResponse`, `filterAction` or `nonForwarding`. |
| `clusterHeader` | string | The request header that names the cluster. |
| `clusterSpecifierPlugin` | string | A cluster specifier plugin by name. |
| `inlineClusterSpecifierPlugin` | object | An inline plugin: `name`, `type`. |
| `redirect` | object | `responseCode`, `scheme`, `host`, `port`, `path`, `prefixRewrite`, `regexPattern`, `regexSubstitution`, `pathRewrite`, `stripQuery`. |
| `directResponse` | object | `status`, `bodySource`, `bodySize`, `bodyFormat`; never the body. |
| `filterActionType` | string | `@type` of a filter action. |
| `responseCode` | integer | Redirect status. |
| `scheme` | string | Redirect scheme. |
| `host` | string | Redirect host. |
| `port` | integer | Redirect port. |
| `prefixRewrite` | string | Redirect prefix rewrite. |
| `regexPattern` | string | Regex rewrite pattern. |
| `regexSubstitution` | string | Redirect regex substitution. |
| `pathRewrite` | string | Redirect path rewrite. |
| `stripQuery` | boolean | Redirect drops the query. |
| `status` | integer | Direct response status. |
| `bodySource` | string | `inline`, `file` or `env`. |
| `bodySize` | integer | Bytes of an inline body. |
| `bodyFormat` | boolean | A body format is set. |

### RouteBackend

| Field | Type | Meaning |
|---|---|---|
| `cluster` | string | The Envoy cluster. |
| `certainty` | string | Certainty of the backend reading. |
| `candidates` | BackendRef[] | `backend` (Ref) and `port`. |
| `backend` | Ref | The backend object. |

### WeightedBackend and Mirror

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Occurrence ID of a weighted backend. |
| `name` | string | Cluster name of a weighted backend. |
| `weight` | integer | Its weight. |
| `overridesFilters` | boolean | It has its own per-filter config. |
| `backend` | Resolution of BackendRef | The backend behind the cluster. |
| `cluster` | string | Cluster name of a mirror. |

### Selection

| Field | Type | Meaning |
|---|---|---|
| `query` | object | `route` (Ref) and `ruleIndex` when `--rule` is set. |
| `ruleIndex` | integer | `--rule`. |
| `strategy` | string | `exact`, `strict` or `known`: the `--select` value used. Always present. |
| `knownHTTPRoutes` | string | Whether the cluster's HTTPRoutes were an input. `listed`: live, the list succeeded. `unavailable`: live, the list failed; the command went on without it and printed a warning on stderr, so nothing was narrowed and `known` chose nothing. `notRead`: `--file`, which calls no Kubernetes API. Always present. Like all of `selection`, it exists only with `--route`; without it, a failed list shows on stderr only. |
| `routes` | object[] | The matched routes, each in `listeners`: the key fields and `chosenBy`. Always present. |
| `inferred` | object[] | Under `exact`, routes with one matching reading that is not exact, or whose rule or match index is unknown or not exact under `--rule`: the key fields and `readings`. Not in `listeners`. Always present; `[]` under `strict` and `known`. |
| `ambiguous` | object[] | Routes with several readings, at least one matching, or one left only by the cluster's HTTPRoutes: the key fields, `readings` and `narrowed`. Not in `listeners`. Always present. |
| `unresolved` | object[] | Routes with no reading whose name carries the HTTPRoute's marker: the key fields. Not in `listeners`. Always present. |
| `id` | string | Occurrence ID; every use of a shared route config is its own entry. |
| `routeConfig` | string | Route config name. |
| `virtualHost` | string | Virtual host name. |
| `name` | string | Envoy route name. |
| `chosenBy` | string | `select` for a route with one matching reading, under any strategy; `known` for one that `--select known` added. |
| `readings` | Reading[] | Every reading, set-aside ones included. |
| `narrowed` | boolean | The cluster's HTTPRoutes set a reading aside. |

### Warning

| Field | Type | Meaning |
|---|---|---|
| `subject` | string | Occurrence ID; absent for a dump-wide warning. |
| `code` | string | xdsview's code, such as `section-skipped`, `rds-missing`, `ecds-ambiguous` or `claim-dropped`. |
| `message` | string | The warning. For `claim-dropped` and `link-dropped`, kgwctl's own words. |

### Section

| Field | Type | Meaning |
|---|---|---|
| `type` | string | The section's `@type`; empty when unreadable. |
| `status` | string | `parsed`, `partial` or `ignored`. |

## BundleManifest

Once its output exists, `bundle` always writes an archive, except on an interrupt during install detection or a fatal write failure (D-030). The exit code follows what the archive holds. The archive holds cluster data when a collector other than `version` finished `ok` or `partial`, or when any item other than `cluster/version.json` was written `ok`. `version` is left out because it writes `version.json` from kgwctl's own build data even when the cluster never answers. A collector that finished `ok` on an empty cluster counts, since the empty result is what the cluster said.

- `0`: the archive holds cluster data, also a partial bundle.
- `2`: the archive holds no cluster data, for example with no reachable cluster, a detection timeout, an `--install` that names no detected install, or a `--timeout` that ran out before any collector finished. The archive still exists, and stderr says `bundle holds no cluster data` with the cause.
- `2`: no archive was written, because of a usage error, an output that exists or cannot be created, a fatal write failure or an interrupt during install detection.

Setup that can fail, such as reading the kubeconfig and creating the spool, comes before the output is created, so it leaves no file. The stderr summary names the failed collectors.

`manifest.json` in a support bundle is one envelope with `kind: BundleManifest`. Every list in it is bounded and has an omitted count. When the manifest still would not fit its size cap, it is replaced by a minimal one with `truncated: true`: build, flags, times, finalization, `excluded`, the omitted counts (`foundOmitted` counts every found install), `memberLimit`, and the scope's namespace and up to 64 installs. The minimal manifest is under 1 MiB, below the smallest manifest cap. The types are those of the `github.com/DuncanDoyle/kgwbundle` module.

### BundleManifest

| Field | Type | Meaning |
|---|---|---|
| `formatVersion` | integer | The bundle format, `1`. Absent in bundles of kgwctl `v0.1.x`, which are format 0. |
| `build` | ManifestBuild | The kgwctl build that wrote the bundle. |
| `context` | string | Kubeconfig context name, after text redaction. |
| `server` | string | The API server, always `<apiserver>`. |
| `flags` | FlagValue[] | Flags of the run. Absent when none. |
| `scope` | Scope | The resolved scope of the run. |
| `window` | Window | The log window. |
| `start` | string | RFC3339 run start time. |
| `sealed` | string | RFC3339 time the collection deadline sealed the bundle. Absent when it did not. |
| `end` | string | RFC3339 run end time. |
| `finalization` | string | Outcome of writing the archive. |
| `replicas` | Replica[] | Controller and proxy Pods of the run. |
| `collectors` | CollectorEntry[] | One entry per collector. |
| `items` | ManifestItem[] | One entry per file or failed item. |
| `excluded` | Exclusion[] | Counts of objects left out, per kind and reason; at most 1024 entries. |
| `replicasOmitted` | integer | Replicas left out of `replicas`. |
| `collectorsOmitted` | integer | Collectors left out of `collectors`. |
| `itemsOmitted` | integer | Items left out of `items`. |
| `truncated` | boolean | True for the minimal manifest. Absent otherwise. |
| `memberLimit` | MemberLimit | The archive member limit and the items refused for it. Kept in the minimal manifest. |
| `proxyInventory` | ProxyInventory | The outcome of the proxy Pod list. Absent when no inventory ran, for example when install detection failed, and in bundles of earlier writers. Kept in the minimal and placeholder manifests. |
| `guarantees` | string[] | Facts the writer vouches for. A fact without its guarantee is unknown. The writer always gives `labels-marked`: every `metadata.labels` value that redaction rewrote holds `[redacted]`, any other value is the API server's, and no label key is removed or renamed. It also covers `selectorsClipped`. The writer always gives `lists` too: `lists`, each item's `list` and each item's `observed` are recorded, so a bundle that lists nothing is told apart from an earlier writer's. `bundle` also gives `install-detection`: the scope's `detection` and `found` are recorded. Absent in bundles of earlier writers. Kept in the minimal and placeholder manifests. |
| `lists` | ListOutcome[] | One outcome per built-in LIST. Absent in bundles of earlier writers, and in the minimal and placeholder manifests. |
| `listsOmitted` | integer | Outcomes left out of `lists`. |

### ListOutcome

One outcome per built-in LIST that produces a population: resources, workloads (Deployments, Pods, Services, EndpointSlices, Events), the Namespace list in all-namespace mode, GatewayClasses in the install collector, and the CRD list. The proxy Pod list has `proxyInventory` instead. A GET, such as a Namespace under `-n` or an install's Deployment, is an independent read: its item has its own `observed`.

An outcome is registered before the first request, accounted per page, and frozen when the collection deadline seals the bundle. Its status says what the writer placed, not what survives in the manifest: a reader that needs the population checks the committed items that name the list (kgwbundle `ProveList`). An empty custom-resource list never proves its domain empty.

Before client-go's decoding is trusted, each page body is checked: `items` is an array, `metadata.continue` is absent or a string, `apiVersion` is the requested group version, `kind` is `<Kind>List` for a built-in kind (any other kind for a custom resource), and each item's `apiVersion` and `kind`, when present, are the requested ones. A page that fails fails the list with reason `undecodable`.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Unique in the bundle: `l1`, `l2`, …, in collector order. Items name it in `list`. |
| `group` | string | The requested API group. Absent for the core group. |
| `version` | string | The requested version. |
| `resource` | string | The requested resource, plural. |
| `kind` | string | The kind discovery gave for the resource. |
| `domain` | string | `namespace` (one namespace), `all-namespaces` (a namespaced kind listed cluster-wide) or `cluster` (a cluster-scoped kind). |
| `namespace` | string | The listed namespace, for `domain: namespace`. |
| `shape` | string | `object` (whole objects), or `projection` for the Namespace files (name and labels) and `crds.json` (metadata only). |
| `status` | string | `complete`, `filtered`, `incomplete`, `denied`, `failed` or `not-attempted`. |
| `reason` | string | Why an incomplete, denied or failed list fell short: `dropped`, `late`, `in-flight`, `no-body`, `undecodable` or `error-after-page`. |
| `pages` | integer | Pages accounted before the seal. |
| `bodyReceived` | boolean | Whether a successful response delivered any body byte, even one that did not decode. |
| `listed` | integer | Objects in the accounted pages. |
| `written` | integer | Objects in the members placed in the archive. |
| `members` | integer | Members due for the list, empty files included, fixed before the first is written. |
| `excluded` | ListExclusion[] | Objects the writer's filters left out, per namespace and reason. |
| `filters` | string[] | Filters applied, even when nothing matched: `keep`, `since` (Events, with `window.since`), `gateway-api-crds`. |
| `listKind` | string | The `kind` of the list envelope the server returned. |
| `observed` | Observed | From the first page's request being sent to the last byte of the last accounted page's body. Absent when no page was accounted. |

The writer's status rules:

- `complete`: every page answered, nothing excluded, no `since` filter, and every member placed with `written` equal to `listed`. A `keep` filter that excluded nothing still gives `complete`.
- `filtered`: as `complete`, but something was excluded or the `since` filter applied, and `written` plus the exclusions equals `listed`. Events are always `filtered`.
- `incomplete`: every page answered, but a member was not placed (reason `dropped`, or `late` when the seal came first) or objects were lost.
- `denied`: a page got a 403. `failed`: another error or the deadline. Reason `no-body` when no page was accounted and no successful response sent a body byte; `error-after-page` after an accounted page; `undecodable` for a page that failed its checks; `in-flight` when the seal came while a page was in flight or between pages. A `failed` list may carry no reason: a successful response whose body was cut off mid-page, with `bodyReceived: true`.
- `not-attempted`: registered, never sent.

A reader may fall back to another read of the same objects only for `denied` or `failed` with reason `no-body`, `pages: 0` and `bodyReceived: false`, and only through the error item that names the outcome.

### ListExclusion

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | The namespace of the left-out objects. Absent for a cluster-scoped kind. |
| `reason` | string | `ownership` or `scope` for the `keep` filter, `since` for Events outside the window, `gateway-api-crds` for other CRDs. |
| `count` | integer | Objects left out. |

### Observed

A read window on kgwctl's clock, the clock of `start` and `capturedAt`, in UTC.

| Field | Type | Meaning |
|---|---|---|
| `start` | string | RFC3339 time the request was last written to the wire on the connection that answered it, never later than its response headers; a read whose transport reported no write or no response has no window: at the HTTP transport for LIST pages, GETs, log streams, metrics scrapes and discovery (the first request of `served.json`), and at the first write on the open tunnel for admin captures and `server_info.json`. |
| `end` | string | RFC3339 time the last byte of the response body was read, before decoding and staging. |

### MemberLimit

An archive holds at most 200 000 members. The writer keeps 4 for `manifest.json`, `errors.txt`, `redactions.json` and `run.log`, so it commits at most 199 996 items. Each item past that is `dropped` with reason `member limit`.

A Kubernetes object over the shared YAML limits of the `kgwbundle` module (nodes, mapping width, depth, no anchors), or a JSON artifact (`check.json`, `version.json`, `served.json`, `crds.json`, `server_info.json`, `certs.json`) over its shared JSON limits (nodes, depth), is `dropped` with reason `structural limit`, even under its size cap. A committed item therefore passes the same shared structural checks that readers apply before decoding. A decode can still fail for other reasons, for example a JSON number too large for a float.

| Field | Type | Meaning |
|---|---|---|
| `limit` | integer | The member limit, `200000`. |
| `refused` | integer | Items dropped because the limit was reached. |

### ProxyInventory

The run lists proxy Pods once. A failed list is also an item at `proxies` (`proxies/<namespace>` with `-n`) with the same status, as before. This field records a success too, so a reader can tell an empty list from a list that never ran.

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `ok` when the list succeeded, else the status of the failed list: `denied`, `failed` or `timeout`. |
| `replicas` | integer | Proxy replicas the list found and kept, before any were cut from `replicas`; `0` when the list failed. Always written; a reader treats an outcome without it, with null, or below zero as invalid. |

Every omission counter (`*Omitted`) and `memberLimit` value is zero or more; a negative one makes the manifest invalid, so the archive is unreadable.

### ManifestBuild

Each string is at most 256 bytes.

| Field | Type | Meaning |
|---|---|---|
| `version` | string | kgwctl version. |
| `commit` | string | Source commit. |
| `date` | string | Build date. |

### FlagValue

Values appear only for `-A`, `--all-controllers`, `--since`, `--tail`, `--timeout`, `--request-timeout`, `--max-size` and `--no-endpoints`. All other flags appear by name only.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Flag name. |
| `value` | string | Flag value. Absent for flags recorded by name only. |

### Scope

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | The `-n` value. Absent for all namespaces. |
| `installs` | Install[] | The selected installs. |
| `allControllers` | boolean | True with `--all-controllers`. Absent otherwise. |
| `workloadNamespaces` | string[] | Namespaces that workloads came from. Absent for all. |
| `installsOmitted` | integer | Installs left out of `installs`. |
| `workloadNamespacesOmitted` | integer | Names left out of `workloadNamespaces`. |
| `outsideBound` | string[] | Backend namespaces of kept routes in the `-n` bound that the bound leaves out. A scope exclusion: shown, not a gap. Nothing from them is requested and no item records them. Absent without `-n`. |
| `outsideBoundOmitted` | integer | Names left out of `outsideBound`. Above zero the manifest is clipped, like the other omitted counts. |
| `detection` | Detection | What install detection saw. Absent in bundles of earlier writers and in the minimal and placeholder manifests. |
| `found` | FoundInstall[] | Every install detection resolved, selected or not. An empty list means detection found none; absent means not recorded, as when detection failed. |
| `foundOmitted` | integer | Installs left out of `found`. Above zero the manifest is clipped. |

### Detection

The facts of install detection, with no verdict. kgwctl does not decide whether a scope proves which install owns a resource; that is the consumer's rule. No consumer may rule out a competing install unless `status` is `complete`, `found` is present, `foundOmitted` is `0` and `rejected` is `0` (kgwbundle `InstallDetection`). These conditions are necessary, not sufficient. Detection reads controller Deployments and Pods in every namespace, also under `-n`.

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `complete` when the Deployment and Pod inputs of detection were read whole and detection settled before its deadline, else `incomplete`. |
| `reason` | string | Why detection is incomplete: `denied` (an input got a 403), `failed` (another error) or `loading` (an input or the load was cut by the deadline). A denial is named over a failure, and a failure over a deadline. |
| `rejected` | integer | Candidates detection rejected though their reads succeeded, such as an install with an invalid ID. Their errors are not recorded, since they can quote cluster data. Absent when detection is incomplete, since the count is then unknown. |
| `observed` | Observed | From the loader's start to detection settling. Every fact in `found` was read inside it. |
| `watchSelectors` | WatchSelector[] | The controller Pod watch selectors that fed detection, one per detector. The Pods detection saw match at least one of them. |

### WatchSelector

| Field | Type | Meaning |
|---|---|---|
| `detector` | string | The detector's name. |
| `selector` | string | Its controller Pod selector, rendered like `selectors` in DiscoveryScope. It gets the pattern pass, so a rewritten label value holds `[redacted]`. |

### FoundInstall

One install as detection saw it. The ID, selectors and `podTemplateHash` get the pattern pass, so a rewritten label value holds `[redacted]`.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The install ID detection resolved: the detector's custom ID, else `<namespace>.<name>`. `--install` and the recorded check report name the install by it. It gets the pattern pass, as the check report does; an ID that holds `[redacted]` cannot join check findings. Two found installs can share an ID, as a downstream detector's custom ID that equals another Deployment's default ID; the ID then names neither, and `--install` with it is a usage error. A found install without it is invalid. |
| `namespace` | string | Namespace of the controller Deployment. |
| `deployment` | string | Name of the controller Deployment. |
| `uid` | string | The Deployment's UID. |
| `generation` | integer | The Deployment's `metadata.generation`. |
| `observedGeneration` | integer | The Deployment's `status.observedGeneration`. |
| `podSelector` | string | The Deployment's `spec.selector`, rendered like `selectors` in DiscoveryScope. |
| `detector` | string | The detector whose `Detect` returned the install during discovery. |
| `controllerNames` | string[] | The GatewayClass controller names the detector claims for the install. |
| `selected` | boolean | True for an install in the scope's `installs`. Absent otherwise. |
| `discovery` | DiscoveryScope | The install's resolved scope. |
| `scopeSource` | string | Where the scope came from: `pod` (a controller Pod's env), `template` (the Deployment's Pod template, when the loader held no Pod), `assumed` (no scope provider, so all namespaces) or `provider` (another registered scope provider). |
| `scopeProvider` | string | The provider's name, for `provider`. |
| `scopePod` | PodRef | The Pod the scope was read from, for `pod`; it is one of `pods`. A found install with source `pod` and no `scopePod` is invalid. |
| `pods` | FoundPod[] | The Pods the loader held for the Deployment: those in its namespace that its `spec.selector` matches, among the Pods a watch selector matched. |

### PodRef

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Pod name. |
| `uid` | string | Pod UID. |

### FoundPod

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Pod name. |
| `uid` | string | Pod UID. |
| `podTemplateHash` | string | The Pod's `pod-template-hash` label. |
| `ready` | boolean | True when the Pod's Ready condition is true. Absent otherwise. |
| `terminating` | boolean | True when the Pod has a deletion timestamp. Absent otherwise. |

### Install

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | Namespace of the controller Deployment. |
| `deployment` | string | Name of the controller Deployment. |
| `chosen` | string | `flag` when `--install` named it, `detected` otherwise. |
| `metricsPort` | integer | Controller metrics port, when known. |
| `discovery` | DiscoveryScope | The namespaces the install watches. |

### DiscoveryScope

| Field | Type | Meaning |
|---|---|---|
| `mode` | string | `all`, `selectors`, `unknown` or `namespaces-unreadable`. |
| `selectors` | string[] | Namespace selectors, at most 64 of at most 256 bytes each. Each one gets the pattern pass before the cut. An empty selector, which matches every namespace, is `<none>`. |
| `selectorsOmitted` | integer | Selectors left out of `selectors`. |
| `selectorsClipped` | integer | Selectors in `selectors` that were cut to 256 bytes. The scope is usable for assignment only as a whole: no selector omitted or clipped, and none holding `[redacted]`. |
| `source` | string | Where the selectors were read from. |
| `reason` | string | Why the mode is `unknown` or `namespaces-unreadable`. For `unknown`, one of these fixed codes: `invalid selector`, `invalid selector list`, `envFrom`, `valueFrom`, `no controller`, `no controller container` or `unresolved`. The controller's own error text is never recorded. |
| `unwatched` | string[] | Names of namespaces the install does not watch. |
| `unwatchedOmitted` | integer | Names left out of `unwatched`. |

### Window

| Field | Type | Meaning |
|---|---|---|
| `start` | string | RFC3339 run start time `T0`. |
| `since` | string | RFC3339 start of the log and Event window. |
| `tail` | integer | Most log lines per stream. |

### Replica

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | Pod namespace. |
| `pod` | string | Pod name. |
| `uid` | string | Pod UID. |
| `role` | string | `controller` or `proxy`. |
| `owner` | string | The install or Gateway the Pod belongs to. Empty for a proxy replica whose Gateway is not known, as can happen with `--all-controllers`, and for one with `identity` `unverified`. |
| `identity` | string | How the owner was matched: `annotation`, `selector` or `unverified`. |
| `ready` | boolean | Whether the Pod is ready. |
| `terminating` | boolean | True while the Pod is terminating. Absent otherwise. |
| `phase` | string | Pod phase. |
| `containers` | ReplicaContainer[] | Containers of the Pod. |
| `startTime` | string | RFC3339 Pod start time. |
| `metricsPort` | integer | Metrics port, when known. |
| `metricsPortDeclared` | boolean | True when the Pod declares the metrics port. Absent otherwise. |

### ReplicaContainer

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Container name. |
| `init` | boolean | True for an init container. Absent otherwise. |
| `restarts` | integer | Restart count. |

### CollectorEntry

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Collector name. |
| `status` | string | `ok`, `partial`, `failed`, `skipped` or `timeout`. |
| `reason` | string | Why a collector was skipped: `flag`, or `no install` when no install was detected. `no install` is recorded only when the absence is known, not when detection was cut short or an input was unreadable. |
| `durationMs` | integer | Run time in milliseconds. |
| `error` | string | Redacted error. When install detection produces no model, no collector starts. Each one not skipped by flag has status `timeout` and an error that names the cause: `install detection timed out`, `install detection failed`, `install detection denied` or `no such install detected`. When `--timeout` itself has passed, the error is `collection deadline reached` instead. When detection is cut but leaves a partial model, collectors run only while `--timeout` has time left. When `--timeout` passes, a collector that has not returned has status `timeout` and the error `collection deadline reached`. A collector that returns after `--timeout` has status `timeout`. It keeps its own redacted error only if it reports before the runner records the final outcome. |
| `late` | integer | Results that arrived after the seal. |

### Exclusion

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | `group/kind`, or the kind alone for the core group. `other` sums the entries over the 1024 limit. |
| `reason` | string | `ownership` or `scope`. |
| `count` | integer | Objects left out. |

### ManifestItem

| Field | Type | Meaning |
|---|---|---|
| `path` | string | Path inside the archive. |
| `size` | integer | Size in bytes. |
| `contentType` | string | Content type of the file. |
| `capturedAt` | string | RFC3339 capture time. |
| `source` | ItemSource | Where the item came from. |
| `status` | string | `ok`, `skipped`, `denied`, `disabled`, `failed`, `timeout` or `dropped`. |
| `reason` | string | Why the item has its status, such as `no install`, `timeout` or `missing kind`. |
| `redactions` | integer | Values redacted in the file. A value that redaction keeps, such as a boolean or a typed Pod field of the key-name rule ([threat model](bundle-threat-model.md#redaction-rules)), is not counted. |
| `list` | string | The `id` of the list outcome whose objects the item holds. An error item of a failed LIST names it too. Absent for other items. |
| `observed` | Observed | The item's own read window: a GET, a log, a metrics scrape, a config dump, stats, certs, `server_info.json` and `served.json`. A failed read keeps its window on its error record only when response headers (or, for a tunnel, response bytes) arrived. Absent for an item of a list, which uses its list's window, for computed items such as `check.json` and `version.json`, and for items of downstream collectors. |

Some items stand for a file that was not written:

- `inventory/detection` records a failed or cut install detection, with a fixed reason (D-030). The bundle is still written.
  - `timeout`: a deadline or a timeout status, such as HTTP 504, ended detection. With a partial model, collectors run only while `--timeout` has time left, and installs and Gateways may be missing. When detection used up `--timeout`, no collector runs and the archive holds no cluster data. Without a model, the archive holds no cluster data.
  - `denied`: detection was refused with a 403. The archive holds no cluster data.
  - `failed`, reason `install detection failed`: any other error, such as no reachable cluster. The archive holds no cluster data.
  - `failed`, reason `no such install detected`: `--install` names no detected install. The archive holds no cluster data.
- A `skipped` item with reason `no install` marks controller output that was left out because no install was detected. It is recorded only when the absence is known.
- `check/<group>/<resource>` has status `denied` when `check` could not read that input. The group is `core` for the core group, and a `#` in the resource becomes `-`, as in `pods-proxy`.
- A `failed` item with reason `missing kind` marks an object that has no kind. It is refused and its content is not written.
- `cluster/served.json` or `cluster/crds.json` with status `denied`, `timeout` or `failed` marks a discovery or CRD read that failed. The file is not written, so a failed read never looks like an empty answer.
- A `failed` item at `cluster`, reason `discovery incomplete: …`, marks a discovery read where some group versions failed. `served.json` is written and lists them under `failures`, and the `api` collector is `partial`.

### ItemSource

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | Namespace of the Pod or object. |
| `pod` | string | Pod name. |
| `uid` | string | Pod UID. |
| `container` | string | Container name. |
| `operation` | string | Operation name, such as `list`, `log`, `config-dump` or `stats`. |
| `identity` | string | For Pod items: `verified`, `changed`, `gone` or `reread-failed`. |

## Bundle API files

The [kgwbundle](https://github.com/DuncanDoyle/kgwbundle) module has both shapes as wire types (`Served`, `CRDs`), and the check report's `Producer`. Its `DecodeServed`, `DecodeCRDs` and `DecodeCheckProducer` read them under the shared JSON limits.

### served.json

`cluster/served.json` is the API server's discovery answer, written by the `api` collector. It lists every served resource of every API group, also kinds with no objects. Subresources are left out. `-n` does not bound it.

| Field | Type | Meaning |
|---|---|---|
| `resources` | ServedResource[] | Served resources, sorted by group, version and resource. |
| `failures` | DiscoveryFailure[] | Group versions whose resources could not be read. Empty when discovery was complete. |

ServedResource has `group` (`""` for the core group), `version`, `resource`, `kind` and `namespaced` (boolean). DiscoveryFailure has `group`, `version` (empty when the failure names no group version), `status` (`denied`, `timeout` or `failed`) and `reason`, the HTTP status and Kubernetes reason only.

### crds.json

`cluster/crds.json` holds the metadata of the CRDs in the Gateway API groups `gateway.networking.k8s.io` and `gateway.networking.x-k8s.io`, written by the `api` collector. Schemas and other annotations are not kept.

| Field | Type | Meaning |
|---|---|---|
| `crds` | CRD[] | Sorted by name. Empty when no Gateway API CRD is installed. |

A CRD has `name`, `servedVersions` (string[], in the CRD's order), and `bundleVersion` and `channel` from the `gateway.networking.k8s.io/bundle-version` and `gateway.networking.k8s.io/channel` annotations, absent when unset or longer than 256 bytes. `clippedAnnotations` (string[], absent when empty) names each of the two annotations whose value was longer than 256 bytes, so its value is unknown rather than unset.

## BundleAnalysis

`bundle analyze -o json|yaml` prints one envelope with `kind: BundleAnalysis` for a readable archive, whatever the exit code. An archive it can't read (a newer format, or one that breaks the reader limits) prints nothing on stdout and exits `2`, with the reason on stderr.

Exit codes, first match wins:

1. `2`: the archive can't be read.
2. `1`: a recorded finding of severity `warning` or `error`, a recomputed finding of severity `warning` or `error` in any install of `recomputed`, or a listener with Envoy error details (`status: rejected`, or any status with `error`). Info findings don't count. A recorded finding that the offline run clears, or leaves undecided, still counts.
3. `2`: `coverage.verdict` is `incomplete`, offline gaps included.
4. `0`: otherwise.

The offline recompute only adds to rows 2 and 3. Against a kgwctl without it, an exit `1` stays `1`, a `2` can become `1` (a recomputed finding), and a `0` can become `1` or `2` (an offline gap). Nothing becomes `0`. A bundle whose manifest records a collector Snellius does not know always has an offline gap, since the controller is then not identified offline.

### BundleAnalysis

| Field | Type | Meaning |
|---|---|---|
| `bundle` | AnalysisHeader | What wrote the bundle, when and with which scope. Always present. |
| `coverage` | Coverage | What the bundle holds and lacks, and the verdict. Always present. |
| `recorded` | Recorded | The check report saved at capture. Always present. |
| `proxies` | AnalysisProxy[] | The inventoried proxy replicas, in manifest order. Always present, `[]` when none. |
| `notEvaluated` | string[] | Evidence this version shows but never decides from: `offline-checks` (while the offline run did not run) or `offline-branches-unsupported` (once it ran: the offline branches outside `recomputed.evaluated`), `logs`, `stats`, `metrics`, `proxy-admin` (Envoy admin output outside the config dump's listeners section). |
| `recomputed` | Recomputed | The offline recompute of the archive on Snellius's stock checks. Always present. |
| `differences` | Difference[] | The recorded and recomputed findings that are not the same in both. Absent when the comparison is skipped (no usable recorded report, or the run did not run); `[]` when it runs and nothing differs. |

Recorded findings stay in `recorded.check` and recomputed ones in `recomputed`. The two lists are never merged.

### Recomputed

The offline run reads only the archive, with Snellius's stock registry. Only the branches in `evaluated` decide coverage; every other branch reads `could-not-check` in this release and is shown, not a gap.

| Field | Type | Meaning |
|---|---|---|
| `ran` | boolean | Whether the run produced a result. |
| `error` | string | Why it did not run: `no capture end`, the run's error, or `offline run panicked: …`. |
| `snellius` | string | The Snellius version that computed the result. Absent when the run did not run. |
| `now` | string | The run's clock: the capture end, RFC3339. Absent when the run did not run. |
| `convergence` | string | Always `unknown`. Absent when the run did not run. |
| `evaluated` | object[] | `check` and `branch` of the branches this version evaluates: `controller pods`/`not-ready` and `stuck rollouts`/`controller`. |
| `installs` | RecomputedInstall[] | The result's installs. Always present, `[]` when none. |
| `selection` | object | The capture's selected installs and how many results decided them: `installs` (`namespace`, `deployment`, `chosen`, and `found`, the detected install ID, on a bundle that guarantees install detection), `reason` (why the detection facts are not usable, once for the whole selection), `selected`, `decided` (result installs that decided every evaluated branch) and `shortfall`. Absent when the run did not run. No result install is labelled selected. |
| `coverage` | object[] | Snellius's notes on the input it could not use: `input` and `reason`. Always present. Shown, not gaps. |
| `adapterRejections` | object[] | Members the bundle adapter rejected: `source` and `reason`. Always present. Any is an `offline` gap. |
| `compared` | boolean | Whether the recorded report was usable and compared. |

### RecomputedInstall

| Field | Type | Meaning |
|---|---|---|
| `install` | string | The engine's install ID. |
| `state` | string | The offline roll-up; never `healthy`. |
| `findings` | RecomputedFinding[] | The findings decided offline. Always present. |
| `branches` | object[] | Every branch Snellius reports: `check`, `branch`, `codes`, `state` (`decided` or `could-not-check`) and `reason`, text for people, not a contract. |

### RecomputedFinding

`id`, `code`, `slug`, `severity`, `install`, `resource`, `message` and `detail` as in [CheckFinding](#checkfinding); `evidence` is the same projection of the typed facts; `compare` is the [Compare](#compare) key and reason. There are no next steps: those are commands against a cluster.

### Difference

| Field | Type | Meaning |
|---|---|---|
| `class` | string | `changed` (same key, another severity or reason token), `cleared-offline` (the key was assessed and nothing was found), `undecided-offline` (any other recorded entry), or `new-offline` (a recomputed finding no recorded entry has). |
| `reason` | string | Why a finding the run cleared is shown as `undecided-offline`: `producer not stock`, `subject not the same object` or `subject UID not recorded`. |
| `key` | string | The comparison key, when there is one. |
| `recorded` | object | The recorded entry: `install`, `id`, `code`, `severity`, `resource` and `compareState` (`present`, `absent` or `unusable`). |
| `recomputed` | RecomputedFinding | The recomputed finding. |

### AnalysisHeader

| Field | Type | Meaning |
|---|---|---|
| `format` | integer | Bundle format; `0` for kgwctl `v0.1.x` bundles. |
| `producer` | object | `version`, `commit` and `date` of the kgwctl build that wrote the bundle. Absent when not recorded. |
| `capture` | object | `start` and `end`, RFC3339. Each is absent when not recorded. |
| `scope` | AnalysisScope | The resolved scope of the run. |
| `unknown` | string[] | Header fields the manifest does not record: `producer`, `capture.start`, `capture.end`. |

### AnalysisScope

A field named in `unknown` is not recorded, so it reads as absent, not as its zero value. A minimal or placeholder manifest leaves most of them unknown.

| Field | Type | Meaning |
|---|---|---|
| `namespace` | string | The `-n` bound; absent means all namespaces. |
| `allControllers` | boolean | `--all-controllers`. |
| `noEndpoints` | boolean | `--no-endpoints`. Shown, not a gap. |
| `installs` | object[] | `namespace`, `deployment`, `chosen` (`flag` or `detected`) and `discovery` (the discovery scope mode). |
| `installsOmitted` | integer | Installs cut from the manifest. |
| `workloadNamespaces` | string[] | Namespaces of workload collection; absent means all. |
| `workloadNamespacesOmitted` | integer | Names cut from the manifest. |
| `outsideBound` | string[] | Backend namespaces the `-n` bound leaves out. A scope exclusion, not a gap. |
| `outsideBoundOmitted` | integer | Names cut from the manifest. |
| `unknown` | string[] | Of `namespace`, `allControllers`, `noEndpoints`, `installs`, `workloadNamespaces`, `outsideBound`. |

### Coverage

| Field | Type | Meaning |
|---|---|---|
| `verdict` | string | `complete` when `gaps` is empty, else `incomplete`. |
| `gaps` | Gap[] | Always present. |
| `items` | ItemCoverage[] | Every record that is not evidence, in manifest order. Always present. |
| `unlisted` | string[] | Payload members that no record commits. Never evidence. |
| `collectors` | object[] | `name`, `status`, `reason`, `error` and `late` (results in flight at the seal) per collector. Always present. |
| `omissions` | object | The manifest's cut counts: `items`, `replicas`, `collectors`, `installs`, `workloadNamespaces`, `outsideBound`, `discoverySelectors`, `discoveryUnwatched`, and `truncated` for a minimal or placeholder manifest. |
| `memberLimit` | MemberLimit | Absent when the manifest records none. |
| `proxyInventory` | object | The proxy Pod list's outcome as the manifest records it: `status`, `replicas` (null when the manifest has no count) and `valid` (a known status and a count of at least zero). Absent when not recorded. |
| `finalization` | string | `complete`, or why the writer stopped early. |
| `exclusions` | Exclusion[] | Objects left out on purpose. Shown, not gaps. |
| `metadata` | object[] | `name`, `present`, `valid` and `clipped` for `manifest.json`, `errors.txt`, `redactions.json` and `run.log`. `redactions.json` also has `partial` when an entry lists its file only in part. |
| `missing` | string[] | Inputs a format 0 bundle lacks. |
| `lists` | ListCoverage[] | The valid list outcomes that do not prove their population, in manifest order. Absent when the bundle has no usable list facts; `[]` when every list proves. Shown, not gaps. |
| `unknownFacts` | UnknownFact[] | The writer facts the bundle does not establish. Always present. Shown, not gaps. |

### ListCoverage

A list proves its population as kgwbundle's `ProveList` decides: a `complete` or `filtered` outcome whose committed members and entries match its counts. An empty list proves its domain empty only for a few built-in kinds, so an empty custom-resource list is shown here too.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The outcome's ID in the manifest. |
| `resource` | string | The request: `group/version/resource`, or `version/resource` for the core group. |
| `domain`, `namespace` | string | `namespace` (with `namespace`), `all-namespaces` or `cluster`. |
| `status`, `listReason` | string | The writer's status and reason token. |
| `reason` | string | Why the bundle does not prove the list. |

### UnknownFact

| `fact` | When |
|---|---|
| `lists` | The writer does not guarantee list outcomes and read windows (`reason: fact not guaranteed by the writer`), the facts are unreadable (a minimal manifest or a malformed field), outcomes were cut (`reason: cut`, with `count`), or some outcomes are invalid (`reason: invalid outcome`, with `count`). |
| `install-detection` | kgwbundle's `InstallDetection` gives a reason: no guarantee, detection unknown or incomplete, found installs missing or cut, or rejected candidates. No competing install can then be ruled out. |
| `labels-marked` | The writer does not guarantee that rewritten label values hold the marker. No discovery scope is then whole. |
| `discovery` | `subject` names an install, selected or found, whose discovery scope is not whole: another mode than `all` or `selectors`, no selector, selectors omitted or clipped, or a selector redacted or not rendered. |

Each has `fact` and `reason`, and `subject` and `count` when they apply.

### Gap

The gap rule is conservative: it doesn't try to tell which evidence a failure affects.

| `kind` | When |
|---|---|
| `records` | Records whose status is not `ok`, whatever produced them; `count` says how many. |
| `unusable` | `ok` records that are not evidence: inconsistent, truncated, identity not verified, or a payload that failed its bounded decode. |
| `unlisted` | Payload members that no record commits. |
| `collector` | A collector that is not `ok` (`--skip` included), had results in flight at the seal (`reason: late`), or is a built-in collector that a whole format 1 manifest does not record (`reason: not recorded`). |
| `manifest` | A cut list (`reason: cut`), a minimal or placeholder manifest, refused members, a format 1 manifest without `memberLimit`, or a finalization other than `complete`. Also `subject: proxyInventory`: not recorded in a whole format 1 manifest, recorded without a known status or a count of at least zero (`reason: invalid`), a failed list (`reason` is its status), or a count that differs from the proxy replicas listed (`reason: replica count differs`). A recorded successful list with `replicas: 0` is the successful empty list, not a gap. |
| `metadata` | A format metadata file that is missing, invalid or clipped. Also `redactions.json` with `reason: partial`: an entry with `findingsOmitted` above zero, or a malformed or repeated entry. That file's messages stay unreliable on their own; the other files keep theirs. |
| `check-report` | `check/check.json` missing, not usable or `incomplete`. |
| `missing-input` | An input a format 0 bundle lacks. |
| `replica` | A proxy replica without a usable config dump, or whose listener evidence is incomplete. |
| `offline` | `subject: run`: the offline run produced no result (`reason` as `recomputed.error`). `subject: selection`: fewer result installs decided every evaluated branch than the capture selected; `count` is the shortfall and `reason` the `could-not-check` reasons Snellius gave on those branches, text for people, not a contract. `subject: adapter-rejections`: the bundle adapter rejected members; `count` says how many. |

Each gap has `kind`, and `subject`, `reason` and `count` when they apply.

### ItemCoverage

| Field | Type | Meaning |
|---|---|---|
| `path` | string | Item path below the root. |
| `status` | string | The record's status. |
| `reason` | string | The record's own reason, as the writer recorded it. |
| `evidence` | string | Why an `ok` record is not evidence. |
| `error` | string | The decode error behind `evidence`. |

### Recorded

| Field | Type | Meaning |
|---|---|---|
| `usable` | boolean | Whether the report is evidence. When false, no finding is shown. |
| `reason` | string | Why it is not usable. |
| `error` | string | The decode error behind `reason`. |
| `schemaVersion` | string | The report's own envelope version, as written at capture. Absent when not usable. |
| `producer` | Producer | kgwctl and Snellius versions that wrote the report. Absent for kgwctl `v0.1.x`. |
| `generatedAt` | string | The check time, RFC3339. |
| `incomplete` | boolean | The report's own flag: some of its inputs were not `ok`. |
| `counts` | Counts | Findings per severity, counted from the findings entries and summed over installs. |
| `check` | Check | The saved `Check` item, as written, unknown fields included. Absent when not usable. Read it with `schemaVersion`. |

The report is not usable, and so a `check-report` gap, when any of these hold:

- its `schemaVersion` is not `kgwctl.kgateway.dev/v1alpha1` or `v1alpha2`, which share the `Check` shape;
- a field of [Check](#check) has a value of the wrong type, at any depth, or is named twice, also in another case, since a JSON decoder lets the last one win;
- a name, known or unknown, appears twice exactly in one object that the [Check](#check) schema defines, since JSON output would keep both and YAML one; the contents of unknown fields and of finding `evidence` are kept as written and not checked; distinct unknown fields are allowed and kept, whatever their case;
- a finding has a severity other than `error`, `warning` or `info`;
- an install's `counts` are missing or differ from its findings entries.

### AnalysisProxy

| Field | Type | Meaning |
|---|---|---|
| `namespace`, `pod`, `uid`, `owner` | string | The replica's identity in the inventory. |
| `usable` | boolean | The config dump is evidence by the replica evidence rule, and parses. |
| `reason` | string | Why the dump is not usable, or why its listener evidence is incomplete. |
| `error` | string | The decode or parse error behind `reason`. |
| `sections` | object | For a usable dump: `used` and `last` listeners section (`-1` for none), `decoded`, `skipped` (entries that did not decode; `null` when the section or a whole list was lost, so the count is unknown), `eligible` and `complete`. |
| `listeners` | AnalysisListener[] | The valid entries of an eligible listeners section. Always present. |
| `routes` | string | Always `unknown`. |
| `routesReason` | string | Why `routes` is unknown: redaction can make different names match, so route joins are never decided from a bundle, and a recapture does not change that. Always present. |
| `convergence` | string | Always `unknown`. |
| `endpoints` | string | `captured`, or `unknown` with `--no-endpoints` or an unusable dump. Not evaluated. |

### AnalysisListener

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Ordinal ID in the dump, such as `L0`. A skipped entry leaves a hole. |
| `name` | string | Listener name, as written. |
| `status` | string | `active`, `warming`, `draining` or `rejected`. |
| `updating`, `draining` | boolean | Envoy's state flags. Absent when false. |
| `lastUpdated` | string | As Envoy wrote it. |
| `error` | object | Envoy's `error_state`: `details` and `lastAttempt`. Also on an active listener that kept serving after a rejected update. |
