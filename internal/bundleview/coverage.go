package bundleview

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/DuncanDoyle/kgwbundle"
)

// Coverage verdicts.
const (
	// VerdictComplete means the bundle has no gap (design §3.3).
	VerdictComplete = "complete"
	// VerdictIncomplete means the bundle has at least one gap.
	VerdictIncomplete = "incomplete"
)

// GapKind names what a gap is about.
type GapKind string

// Gap kinds of the conservative gap rule (design §3.3).
const (
	// GapRecords counts manifest records whose status is not ok.
	GapRecords GapKind = "records"
	// GapUnusable counts ok records that are not evidence: inconsistent,
	// truncated, identity not verified, or a payload that failed its decode.
	GapUnusable GapKind = "unusable"
	// GapUnlisted counts payload members that no record commits.
	GapUnlisted GapKind = "unlisted"
	// GapCollector is a collector whose status is not ok, or that had
	// results in flight at the seal.
	GapCollector GapKind = "collector"
	// GapManifest is a cut, truncated or unfinished manifest, or members
	// refused for the member limit.
	GapManifest GapKind = "manifest"
	// GapMetadata is a format metadata file that is missing, invalid or
	// clipped.
	GapMetadata GapKind = "metadata"
	// GapCheckReport is a recorded check report that is not usable, or
	// that is incomplete.
	GapCheckReport GapKind = "check-report"
	// GapMissingInput is an input the bundle's format lacks (format 0).
	GapMissingInput GapKind = "missing-input"
	// GapReplica is an inventoried proxy replica without complete listener
	// evidence (design §6.4).
	GapReplica GapKind = "replica"
	// GapOffline is an offline recompute gap (design §15.6); Subject is
	// GapSubjectRun, GapSubjectSelection or GapSubjectAdapterRejections.
	GapOffline GapKind = "offline"
)

// Gap reasons this package writes; module reasons and statuses pass through.
const (
	reasonNotOK       = "status not ok"
	reasonNotEvidence = "not evidence"
	reasonUnlisted    = "no record commits the member"
	reasonLate        = "late"
	reasonCut         = "cut"
	reasonTruncated   = "minimal or placeholder manifest"
	reasonNotRecorded = "not recorded"
	reasonRefused     = "refused"
	reasonMissing     = "missing"
	reasonInvalid     = "invalid"
	reasonClipped     = "clipped"
	reasonIncomplete  = "incomplete"
	reasonFormat0     = "format 0"
	reasonPartial     = "partial"
	// reasonCountDiffers: the proxy list's count differs from the proxy replicas listed.
	reasonCountDiffers = "replica count differs"
)

// RequiredCollectors are the built-in collectors every format 1 writer
// records, skipped ones included.
var RequiredCollectors = []string{"resources", "workloads", "install", "version", "api", "check", "logs",
	"controller-metrics", "proxy-metrics", "proxy-admin"}

// Gap is one reason the coverage verdict is not complete.
type Gap struct {
	Kind GapKind `json:"kind"`
	// Subject names what the gap is about: a collector, a metadata file, a
	// manifest counter, an input or a replica.
	Subject string `json:"subject,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Count   int    `json:"count,omitempty"`
}

// Coverage is what the bundle holds and what it lacks (R6, R7). Gaps decide
// the verdict; the other fields are the detail behind them.
type Coverage struct {
	// Verdict is VerdictComplete when Gaps is empty, else VerdictIncomplete.
	Verdict string `json:"verdict"`
	Gaps    []Gap  `json:"gaps"`
	// Items are the records that are not evidence, in manifest order.
	Items []ItemCoverage `json:"items"`
	// Unlisted are payload members no record commits; never evidence.
	Unlisted   []string    `json:"unlisted,omitempty"`
	Collectors []Collector `json:"collectors"`
	Omissions  Omissions   `json:"omissions"`
	// MemberLimit is absent when the manifest records none (format 0).
	MemberLimit *MemberLimit `json:"memberLimit,omitempty"`
	// ProxyInventory is the proxy list's outcome; absent when not recorded.
	ProxyInventory *ProxyInventory `json:"proxyInventory,omitempty"`
	// Finalization is "complete", or why the writer stopped early.
	Finalization string `json:"finalization,omitempty"`
	// Exclusions are objects left out on purpose: shown, not gaps.
	Exclusions []Exclusion `json:"exclusions,omitempty"`
	Metadata   []Metadata  `json:"metadata"`
	// Missing are the inputs the bundle's format lacks (format 0).
	Missing []string `json:"missing,omitempty"`
	// Lists are the valid list outcomes that do not prove their population,
	// in manifest order; nil when the bundle has no usable list facts.
	// Shown, not gaps.
	Lists []ListCoverage `json:"lists,omitzero"`
	// UnknownFacts are the writer facts (design §14) the bundle does not
	// establish. Shown, not gaps.
	UnknownFacts []UnknownFact `json:"unknownFacts"`
}

// ListCoverage is a list outcome that does not prove its population.
type ListCoverage struct {
	ID string `json:"id"`
	// Resource is the request: group/version/resource, version/resource for the core group.
	Resource  string `json:"resource"`
	Domain    string `json:"domain"`
	Namespace string `json:"namespace,omitempty"`
	// Status and ListReason are the writer's status and reason token.
	Status     string `json:"status"`
	ListReason string `json:"listReason,omitempty"`
	// Reason is why the bundle does not prove the list (kgwbundle.ProveList).
	Reason string `json:"reason"`
}

// Writer facts an UnknownFact names.
const (
	FactLists            = "lists"
	FactInstallDetection = "install-detection"
	FactLabelsMarked     = "labels-marked"
	FactDiscovery        = "discovery"
)

// UnknownFact is a writer fact the bundle does not establish.
type UnknownFact struct {
	Fact string `json:"fact"`
	// Subject names the install of a discovery scope.
	Subject string `json:"subject,omitempty"`
	Reason  string `json:"reason"`
	Count   int    `json:"count,omitempty"`
}

// ItemCoverage is one record that is not evidence.
type ItemCoverage struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	// Reason is the record's own reason, as the writer recorded it.
	Reason string `json:"reason,omitempty"`
	// Evidence says why an ok record is not evidence.
	Evidence string `json:"evidence,omitempty"`
	// Error is the decode error behind Evidence, when there is one.
	Error string `json:"error,omitempty"`
}

// Collector is the outcome of one collector.
type Collector struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	// Reason says why it was skipped, for example "flag".
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// Late counts results in flight at the seal, which the bundle lacks.
	Late int `json:"late,omitempty"`
}

// Omissions are the manifest's counts of entries cut to bound it. Any count
// above zero, or Truncated, is a gap.
type Omissions struct {
	Items              int `json:"items"`
	Replicas           int `json:"replicas"`
	Collectors         int `json:"collectors"`
	Installs           int `json:"installs"`
	WorkloadNamespaces int `json:"workloadNamespaces"`
	OutsideBound       int `json:"outsideBound"`
	// DiscoverySelectors and DiscoveryUnwatched sum the cuts over installs.
	DiscoverySelectors int `json:"discoverySelectors"`
	DiscoveryUnwatched int `json:"discoveryUnwatched"`
	// Truncated marks the writer's minimal or placeholder manifest.
	Truncated bool `json:"truncated"`
}

// MemberLimit is the writer's member limit and the items it refused.
type MemberLimit struct {
	Limit   int `json:"limit"`
	Refused int `json:"refused"`
}

// ProxyInventory is the outcome of the run's proxy Pod list.
type ProxyInventory struct {
	// Status is ok, or the failed list's status, as recorded.
	Status string `json:"status"`
	// Replicas is the recorded count; null when the manifest has none.
	Replicas *int `json:"replicas"`
	// Valid means a known status and a count of at least zero.
	Valid bool `json:"valid"`
}

// Exclusion counts objects left out of the bundle, per kind and reason.
type Exclusion struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// Metadata is the state of one format metadata file.
type Metadata struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	Valid   bool   `json:"valid"`
	Clipped bool   `json:"clipped"`
	// Partial means redactions.json lists some file only in part.
	Partial bool `json:"partial,omitempty"`
}

// newCoverage builds the coverage of b and applies the conservative gap rule
// of design §3.3. replicaGaps are the replica listener evidence gaps, which
// the proxies section decides; they are appended last.
func newCoverage(b *kgwbundle.Bundle, replicaGaps []Gap) Coverage {
	c := newCoverageFrom(b, replicaGaps, decodeRecorded(b))
	c.finish()
	return c
}

// finish sets the verdict from the gaps; call it once every gap is in.
func (c *Coverage) finish() {
	c.Verdict = VerdictComplete
	if len(c.Gaps) > 0 {
		c.Verdict = VerdictIncomplete
	}
}

// newCoverageFrom is newCoverage with the recorded report already decoded,
// so an analysis decodes it once. It leaves the verdict to finish.
func newCoverageFrom(b *kgwbundle.Bundle, replicaGaps []Gap, rec recordedResult) Coverage {
	m := b.Manifest()
	c := Coverage{
		Gaps:         []Gap{},
		Collectors:   []Collector{},
		Finalization: m.Finalization,
		Unlisted:     b.Unlisted(),
		Missing:      b.Missing(),
	}
	c.Items = itemCoverage(b, m, rec)
	notOK, unusable := 0, 0
	for _, it := range c.Items {
		if it.Status != string(kgwbundle.ItemOK) {
			notOK++
		} else {
			unusable++
		}
	}
	c.gap(notOK > 0, Gap{Kind: GapRecords, Reason: reasonNotOK, Count: notOK})
	c.gap(unusable > 0, Gap{Kind: GapUnusable, Reason: reasonNotEvidence, Count: unusable})
	c.gap(len(c.Unlisted) > 0, Gap{Kind: GapUnlisted, Reason: reasonUnlisted, Count: len(c.Unlisted)})

	for _, e := range b.Collectors() {
		c.Collectors = append(c.Collectors, Collector{Name: e.Name, Status: string(e.Status), Reason: e.Reason, Error: e.Error, Late: e.Late})
		switch {
		case e.Status != kgwbundle.CollectorOK:
			c.gap(true, Gap{Kind: GapCollector, Subject: e.Name, Reason: string(e.Status), Count: e.Late})
		case e.Late > 0:
			c.gap(true, Gap{Kind: GapCollector, Subject: e.Name, Reason: reasonLate, Count: e.Late})
		}
	}

	// A cut or truncated manifest is already a gap, and may drop names.
	if o := b.Omissions(); m.FormatVersion >= 1 && !o.Truncated && o.Collectors == 0 {
		for _, name := range RequiredCollectors {
			if !slices.ContainsFunc(c.Collectors, func(e Collector) bool { return e.Name == name }) {
				c.gap(true, Gap{Kind: GapCollector, Subject: name, Reason: reasonNotRecorded})
			}
		}
	}

	c.manifest(b, m)
	c.metadata(b)
	c.check(rec)
	for _, in := range c.Missing {
		c.gap(true, Gap{Kind: GapMissingInput, Subject: in, Reason: reasonFormat0})
	}
	c.Gaps = append(c.Gaps, replicaGaps...)

	for _, e := range m.Excluded {
		c.Exclusions = append(c.Exclusions, Exclusion(e))
	}
	// Writer facts are shown only; they never decide the verdict (design §14.2).
	c.Lists, c.UnknownFacts = listCoverage(b), unknownFacts(b)
	return c
}

func (c *Coverage) gap(when bool, g Gap) {
	if when {
		c.Gaps = append(c.Gaps, g)
	}
}

// addSaturating adds two counters of at least zero (kgwbundle refuses
// negative ones) and stops at math.MaxInt.
func addSaturating(a, b int) int {
	if b > math.MaxInt-a {
		return math.MaxInt
	}
	return a + b
}

// manifest records the omission counters, the member limit and the
// finalization, each a gap when the manifest is not whole.
func (c *Coverage) manifest(b *kgwbundle.Bundle, m kgwbundle.Manifest) {
	o, s := b.Omissions(), m.Scope
	c.Omissions = Omissions{Items: o.Items, Replicas: o.Replicas, Collectors: o.Collectors, Installs: s.InstallsOmitted,
		WorkloadNamespaces: s.WorkloadNamespacesOmitted, OutsideBound: s.OutsideBoundOmitted, Truncated: o.Truncated}
	// The counts saturate: an overflowing sum must never read as no cut.
	for _, in := range s.Installs {
		c.Omissions.DiscoverySelectors = addSaturating(c.Omissions.DiscoverySelectors, in.Discovery.SelectorsOmitted)
		c.Omissions.DiscoveryUnwatched = addSaturating(c.Omissions.DiscoveryUnwatched, in.Discovery.UnwatchedOmitted)
	}
	for _, n := range []struct {
		name  string
		count int
	}{
		{"items", o.Items}, {"replicas", o.Replicas}, {"collectors", o.Collectors},
		{"installs", c.Omissions.Installs}, {"workloadNamespaces", c.Omissions.WorkloadNamespaces},
		{"outsideBound", c.Omissions.OutsideBound}, {"discoverySelectors", c.Omissions.DiscoverySelectors},
		{"discoveryUnwatched", c.Omissions.DiscoveryUnwatched},
	} {
		c.gap(n.count > 0, Gap{Kind: GapManifest, Subject: n.name, Reason: reasonCut, Count: n.count})
	}
	c.gap(o.Truncated, Gap{Kind: GapManifest, Subject: "truncated", Reason: reasonTruncated})

	switch ml := o.MemberLimit; {
	case ml != (kgwbundle.MemberLimit{}):
		c.MemberLimit = &MemberLimit{Limit: ml.Limit, Refused: ml.Refused}
		c.gap(ml.Refused > 0, Gap{Kind: GapManifest, Subject: "memberLimit", Reason: reasonRefused, Count: ml.Refused})
	case m.FormatVersion >= 1:
		// The writer records it from format 1 on, so its absence could hide refusals.
		c.gap(true, Gap{Kind: GapManifest, Subject: "memberLimit", Reason: reasonNotRecorded})
	}
	c.proxyInventory(m, o)
	switch m.Finalization {
	case "complete":
	case "":
		c.gap(true, Gap{Kind: GapManifest, Subject: "finalization", Reason: reasonNotRecorded})
	default:
		c.gap(true, Gap{Kind: GapManifest, Subject: "finalization", Reason: m.Finalization})
	}
}

// proxyInventory records the proxy list's outcome. From format 1 it must be
// recorded, ok, and match the proxy replicas listed; a successful empty list
// is no gap (design §3.3).
func (c *Coverage) proxyInventory(m kgwbundle.Manifest, o kgwbundle.Omissions) {
	pi := m.ProxyInventory
	if pi == nil {
		// Format 0 never records it; a truncated manifest is already a gap.
		c.gap(m.FormatVersion >= 1 && !o.Truncated, Gap{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonNotRecorded})
		return
	}
	c.ProxyInventory = &ProxyInventory{Status: string(pi.Status), Replicas: pi.Replicas, Valid: pi.Valid()}
	switch {
	case !pi.Valid():
		// No count or an unknown status proves nothing about the inventory.
		c.gap(true, Gap{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonInvalid})
		return
	case pi.Status != kgwbundle.ItemOK:
		c.gap(true, Gap{Kind: GapManifest, Subject: "proxyInventory", Reason: string(pi.Status)})
		return
	}
	listed := 0
	for _, r := range m.Replicas {
		if r.Role == roleProxy {
			listed++
		}
	}
	// Only an actual cut, which is its own gap, leaves replicas uncounted.
	cut := o.Replicas > 0 || o.Truncated
	c.gap(!cut && listed != *pi.Replicas,
		Gap{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonCountDiffers, Count: *pi.Replicas})
}

// metadata records each format metadata file. One that is missing, invalid
// or clipped is a gap; a clipped manifest is already a manifest gap.
func (c *Coverage) metadata(b *kgwbundle.Bundle) {
	c.Metadata = make([]Metadata, 0, len(kgwbundle.MetadataFiles))
	for _, name := range kgwbundle.MetadataFiles {
		s := b.Metadata(name)
		md := Metadata{Name: name, Present: s.Present, Valid: s.Valid, Clipped: s.Clipped}
		md.Partial = name == kgwbundle.RedactionsFile && s.Valid && b.RedactionsPartial()
		c.Metadata = append(c.Metadata, md)
		switch {
		case !s.Present:
			c.gap(true, Gap{Kind: GapMetadata, Subject: name, Reason: reasonMissing})
		case !s.Valid:
			c.gap(true, Gap{Kind: GapMetadata, Subject: name, Reason: reasonInvalid})
		case s.Clipped && name == kgwbundle.ManifestFile:
			// Each cut counter is its own manifest gap; this catches any the module adds.
			c.gap(clippedManifestUncovered(c.Gaps), Gap{Kind: GapMetadata, Subject: name, Reason: reasonClipped})
		case s.Clipped:
			c.gap(true, Gap{Kind: GapMetadata, Subject: name, Reason: reasonClipped})
		case md.Partial:
			// R20: some file's redaction facts are cut; §5.5 still judges each file alone.
			c.gap(true, Gap{Kind: GapMetadata, Subject: name, Reason: reasonPartial})
		}
	}
}

// clippedManifestUncovered reports whether a clipped manifest has no manifest
// gap yet, so the clip itself must be the gap.
func clippedManifestUncovered(gaps []Gap) bool {
	return !slices.ContainsFunc(gaps, func(g Gap) bool { return g.Kind == GapManifest })
}

// check makes the recorded check report a gap when it is missing, not
// usable, or lists incomplete inputs.
func (c *Coverage) check(rec recordedResult) {
	if rec.reason != "" {
		c.gap(true, Gap{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(rec.reason)})
		return
	}
	c.gap(rec.r.incomplete > 0, Gap{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: reasonIncomplete, Count: rec.r.incomplete})
}

// itemCoverage lists, in manifest order, every record that is not ok and
// every ok record that is not evidence (R7).
func itemCoverage(b *kgwbundle.Bundle, m kgwbundle.Manifest, rec recordedResult) []ItemCoverage {
	items := []ItemCoverage{}
	seen := map[string]bool{}
	for _, it := range m.Items {
		if seen[it.Path] {
			continue
		}
		seen[it.Path] = true
		for _, r := range b.Records(it.Path) {
			ic := ItemCoverage{Path: r.Path, Status: string(r.Status), Reason: r.Reason}
			switch {
			case r.Status != kgwbundle.ItemOK:
			case !r.Committed:
				ic.Evidence = string(kgwbundle.ReasonInconsistent)
			default:
				reason, err := evidence(b, r, rec)
				if reason == "" {
					continue
				}
				ic.Evidence = string(reason)
				if err != nil {
					ic.Error = err.Error()
				}
			}
			items = append(items, ic)
		}
	}
	return items
}

// evidence applies the module's evidence rule and shared decode to the
// committed record r, and returns why it is not evidence.
func evidence(b *kgwbundle.Bundle, r kgwbundle.Record, rec recordedResult) (kgwbundle.Reason, error) {
	var ev kgwbundle.Evidence
	var reason kgwbundle.Reason
	switch r.Path {
	case kgwbundle.ServedPath:
		_, ev, reason = kgwbundle.DecodeServed(b)
	case kgwbundle.CRDsPath:
		_, ev, reason = kgwbundle.DecodeCRDs(b)
	case kgwbundle.CheckPath:
		return rec.reason, rec.err
	default:
		switch r.ContentType {
		case kgwbundle.ContentObject:
			var v any
			ev, reason = kgwbundle.DecodeEvidence(b, r.Path, r.ContentType, &v)
		case kgwbundle.ContentJSON:
			var v json.RawMessage
			ev, reason = kgwbundle.DecodeEvidence(b, r.Path, r.ContentType, &v)
		case kgwbundle.ContentConfigDump:
			// The dump pre-check DumpEvidence applies, without its replica join.
			if ev, reason = kgwbundle.ItemEvidence(b, r.Path); reason == "" {
				if err := kgwbundle.ScanJSON(ev.Data, kgwbundle.DefaultDumpLimits); err != nil {
					return kgwbundle.ReasonUndecodable, err
				}
			}
		default:
			ev, reason = kgwbundle.ItemEvidence(b, r.Path)
		}
	}
	return reason, ev.Err
}

// notEvaluated is the evidence this version shows but does not decide from:
// everything outside the manifest, the check report and the listeners.
// "proxy-admin" is the admin output outside the dump's listeners section:
// server_info, certs, clusters and the other config dump sections.
// Once the offline run ran, "offline-branches-unsupported" (the branches
// outside Recomputed.Evaluated) replaces "offline-checks".
func notEvaluated(ran bool) []string {
	offline := "offline-checks"
	if ran {
		offline = "offline-branches-unsupported"
	}
	return []string{offline, "logs", "stats", "metrics", "proxy-admin"}
}
