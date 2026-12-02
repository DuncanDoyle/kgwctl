package bundleview

import (
	"bytes"
	"strings"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/model"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/parser"
)

// Unknown is the value of evidence a bundle never decides (design §6.4).
const Unknown = "unknown"

// RoutesUnknownReason says why route joins are never decided from a bundle,
// so a recapture leaves them unknown too (design §6.4, §10).
const RoutesUnknownReason = "route joins are not decided from a bundle: redaction can make different names match"

// Endpoint evidence states of a proxy replica.
const (
	// EndpointsCaptured means the dump was requested with endpoints. 4c.3
	// shows this but evaluates no endpoint evidence.
	EndpointsCaptured = "captured"
)

// Proxy is the evidence of one inventoried proxy replica (R10, R11).
type Proxy struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	UID       string `json:"uid,omitempty"`
	Owner     string `json:"owner,omitempty"`
	// Usable means the config dump is evidence by the replica evidence rule
	// and the parser could read it.
	Usable bool `json:"usable"`
	// Reason says why the dump is not usable, or why its listener evidence
	// is not complete; empty when both hold.
	Reason string `json:"reason,omitempty"`
	// Error is the decode or parse error behind Reason, when there is one.
	Error string `json:"error,omitempty"`
	// Sections are the listener section facts of a usable dump.
	Sections *ListenerSections `json:"sections,omitempty"`
	// Listeners are the valid entries of an eligible listener section;
	// empty when the section is not eligible.
	Listeners []Listener `json:"listeners"`
	// Routes and Convergence are always Unknown from a bundle.
	Routes string `json:"routes"`
	// RoutesReason says why Routes is unknown (design §10).
	RoutesReason string `json:"routesReason"`
	Convergence  string `json:"convergence"`
	// Endpoints is EndpointsCaptured, or Unknown when the dump has none.
	Endpoints string `json:"endpoints"`
}

// ListenerSections are the listener section facts of a dump and what the
// listener section rule decides from them (design §6.4).
type ListenerSections struct {
	// Used is the dump section the listeners came from; Last is the last
	// listeners section. -1 means none.
	Used    int  `json:"used"`
	Last    int  `json:"last"`
	Decoded bool `json:"decoded"`
	// Skipped counts entries of the used section that did not decode; null
	// when a whole listener list was lost, so the count is unknown.
	Skipped *int `json:"skipped"`
	// Eligible means the valid entries count as evidence; Complete means
	// also that none was skipped.
	Eligible bool `json:"eligible"`
	Complete bool `json:"complete"`
}

// Listener is one listener as Envoy dumped it: listener-level evidence only.
type Listener struct {
	// ID is the ordinal ID in the dump, such as L0; a skipped entry leaves a hole.
	ID          string `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Updating    bool   `json:"updating,omitempty"`
	Draining    bool   `json:"draining,omitempty"`
	LastUpdated string `json:"lastUpdated,omitempty"`
	// Error is Envoy's error_state: its last update of the listener was rejected.
	Error *ListenerError `json:"error,omitempty"`
}

// ListenerError is a listener's error_state as Envoy wrote it.
type ListenerError struct {
	Details     string `json:"details"`
	LastAttempt string `json:"lastAttempt,omitempty"`
}

// HasError reports whether the listener carries Envoy's error details: it
// was rejected, or has an error_state while it serves.
func (l Listener) HasError() bool {
	return l.Status == listenerRejected || l.Error != nil
}

// HasListenerError reports whether a listener of p has Envoy error details.
func (p Proxy) HasListenerError() bool {
	for _, l := range p.Listeners {
		if l.HasError() {
			return true
		}
	}
	return false
}

const listenerRejected = "rejected"

// reasonDumpUnparsed means the parser could not read the dump at all.
const reasonDumpUnparsed = "config dump did not parse"

// roleProxy is the inventory role of a proxy replica.
const roleProxy = "proxy"

// listenersType is the @type of a ListenersConfigDump section.
const listenersType = "type.googleapis.com/envoy.admin.v3.ListenersConfigDump"

// newProxies builds the evidence of every inventoried proxy replica, in
// manifest order, and the replica gaps of the coverage (design §3.3).
func newProxies(b *kgwbundle.Bundle) ([]Proxy, []Gap) {
	ps := []Proxy{}
	var gaps []Gap
	for _, r := range b.Manifest().Replicas {
		if r.Role != roleProxy {
			continue
		}
		p := newProxy(b, r)
		if p.Reason != "" {
			gaps = append(gaps, Gap{Kind: GapReplica, Subject: r.Namespace + "/" + r.Pod, Reason: p.Reason})
		}
		ps = append(ps, p)
	}
	return ps, gaps
}

// newProxy applies the replica evidence rule (design §6.4): the dump joins
// the replica through the module, and only its listeners section is parsed.
func newProxy(b *kgwbundle.Bundle, r kgwbundle.Replica) Proxy {
	p := Proxy{Namespace: r.Namespace, Pod: r.Pod, UID: r.UID, Owner: r.Owner, Listeners: []Listener{},
		Routes: Unknown, RoutesReason: RoutesUnknownReason, Convergence: Unknown, Endpoints: Unknown}
	d, reason := kgwbundle.DumpEvidence(b, r)
	if reason != "" {
		p.Reason = string(reason)
		if d.Err != nil {
			p.Error = d.Err.Error()
		}
		return p
	}
	snap, err := parser.Parse(bytes.NewReader(d.Data), parser.Options{ListenersOnly: true})
	if err != nil {
		// A dump the parser can't read is no evidence at all.
		p.Reason, p.Error = reasonDumpUnparsed, err.Error()
		return p
	}
	p.Usable = true
	if d.EndpointsCaptured {
		p.Endpoints = EndpointsCaptured
	}
	facts, listLost := listenerFacts(snap)
	v := kgwbundle.ListenerEvidence(facts)
	p.Reason = string(v.Reason)
	p.Sections = &ListenerSections{Used: facts.Used, Last: facts.Last, Decoded: facts.Decoded,
		Eligible: v.Eligible, Complete: v.Complete}
	if !listLost {
		p.Sections.Skipped = &facts.Skipped
	}
	if !v.Eligible {
		return p
	}
	for _, l := range snap.Listeners {
		out := Listener{ID: string(l.ID), Name: l.Name, Status: string(l.State.Status), Updating: l.State.Updating,
			Draining: l.State.Draining, LastUpdated: l.State.LastUpdated}
		if e := l.State.Error; e != nil {
			out.Error = &ListenerError{Details: e.Details, LastAttempt: e.LastAttempt}
		}
		p.Listeners = append(p.Listeners, out)
	}
	return p
}

// listLostPrefix starts xdsview's warning for a listeners section or list
// that did not decode; xdsview v0.9.0 has no field for it (xdsview#35).
const listLostPrefix = "skipped ListenersConfigDump"

// listenerFacts derives the listener section facts from a listener-only
// parse. Only the used section is decoded, so every listener warning is
// from it. listLost means the section or a whole list was lost, so the
// skipped count is unknown; Skipped is then at least 1 only so that
// ListenerEvidence calls it incomplete.
func listenerFacts(s *model.Snapshot) (f kgwbundle.ListenerSections, listLost bool) {
	f = kgwbundle.ListenerSections{Used: s.Coverage.Listeners, Last: -1}
	for i, sec := range s.Coverage.Sections {
		// A section without a readable @type may be a later listeners section.
		if sec.Type == listenersType || sec.Type == "" {
			f.Last = i
		}
	}
	if f.Used < 0 || f.Used >= len(s.Coverage.Sections) {
		f.Used = -1
		return f, false
	}
	for _, w := range s.Warnings {
		switch {
		case w.Code == model.WarnListenerSkipped:
			f.Skipped++
		case w.Code == model.WarnSectionSkipped && strings.HasPrefix(w.Message, listLostPrefix):
			listLost = true
		}
	}
	// A partial section with no warning we know of is treated as a lost list.
	listLost = listLost || s.Coverage.Sections[f.Used].Status == model.CoveragePartial && f.Skipped == 0
	if listLost && len(s.Listeners) == 0 {
		// Nothing of the section decoded.
		f.Used, f.Skipped = -1, 0
		return f, true
	}
	if listLost {
		f.Skipped = max(f.Skipped, 1)
	}
	f.Decoded = true
	return f, listLost
}
