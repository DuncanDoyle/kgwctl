package bundleview

import (
	"slices"

	"github.com/DuncanDoyle/kgwbundle"
)

// Reasons of an UnknownFact that this package writes; module reasons pass through.
const (
	reasonUnreadable     = "unreadable"
	reasonInvalidOutcome = "invalid outcome"
	reasonMode           = "discovery mode "
	reasonNoSelector     = "no selector"
	reasonSelectorsCut   = "selectors omitted"
	reasonSelectorsClip  = "selectors clipped"
	reasonSelectorMarked = "selector redacted or not rendered"
)

// listCoverage returns the valid list outcomes of b that do not prove their
// population, or nil when b has no usable list facts.
func listCoverage(b *kgwbundle.Bundle) []ListCoverage {
	lists, ok := b.Lists()
	if !ok {
		return nil
	}
	out := []ListCoverage{}
	for _, l := range lists {
		o := l.Outcome
		_, reason := b.ProveList(o.ID)
		if reason == "" {
			continue
		}
		res := o.Version + "/" + o.Resource
		if o.Group != "" {
			res = o.Group + "/" + res
		}
		out = append(out, ListCoverage{ID: o.ID, Resource: res, Domain: string(o.Domain), Namespace: o.Namespace,
			Status: string(o.Status), ListReason: string(o.Reason), Reason: string(reason)})
	}
	return out
}

// unknownFacts returns the writer facts b does not establish: list facts,
// install detection, the label guarantee, and discovery scopes not whole.
func unknownFacts(b *kgwbundle.Bundle) []UnknownFact {
	facts := []UnknownFact{}
	add := func(f UnknownFact) { facts = append(facts, f) }
	m := b.Manifest()

	lists, ok := b.Lists()
	switch {
	case !b.Guaranteed(kgwbundle.GuaranteeLists):
		add(UnknownFact{Fact: FactLists, Reason: string(kgwbundle.ReasonNotGuaranteed)})
	case !ok:
		// A truncated manifest or a malformed lists field.
		add(UnknownFact{Fact: FactLists, Reason: reasonUnreadable})
	default:
		if n := b.Omissions().Lists; n > 0 {
			add(UnknownFact{Fact: FactLists, Reason: reasonCut, Count: n})
		}
		if n := len(m.Lists) - len(lists); n > 0 {
			add(UnknownFact{Fact: FactLists, Reason: reasonInvalidOutcome, Count: n})
		}
	}

	_, found, reason := b.InstallDetection()
	if reason != "" {
		add(UnknownFact{Fact: FactInstallDetection, Reason: string(reason)})
	}

	if !b.Guaranteed(kgwbundle.GuaranteeLabelsMarked) {
		// Without the guarantee no discovery scope is whole; one fact says so.
		add(UnknownFact{Fact: FactLabelsMarked, Reason: string(kgwbundle.ReasonNotGuaranteed)})
		return facts
	}
	scopes := func(ns, deployment string, d kgwbundle.DiscoveryScope) {
		if !b.SelectorsWhole(d) {
			add(UnknownFact{Fact: FactDiscovery, Subject: ns + "/" + deployment, Reason: notWhole(d)})
		}
	}
	for _, in := range m.Scope.Installs {
		scopes(in.Namespace, in.Deployment, in.Discovery)
	}
	// Found installs that are not in Scope.Installs: the competitors detection saw.
	for _, f := range found {
		if !slices.ContainsFunc(m.Scope.Installs, func(in kgwbundle.Install) bool {
			return in.Namespace == f.Namespace && in.Deployment == f.Deployment
		}) {
			scopes(f.Namespace, f.Deployment, f.Discovery)
		}
	}
	return facts
}

// notWhole says why SelectorsWhole refuses d.
func notWhole(d kgwbundle.DiscoveryScope) string {
	switch {
	case d.Mode != "selectors":
		return reasonMode + d.Mode
	case len(d.Selectors) == 0:
		return reasonNoSelector
	case d.SelectorsOmitted > 0:
		return reasonSelectorsCut
	case d.SelectorsClipped > 0:
		return reasonSelectorsClip
	case slices.ContainsFunc(d.Selectors, func(s string) bool {
		return s == kgwbundle.SelectorError || kgwbundle.LabelRewritten(s)
	}):
		return reasonSelectorMarked
	}
	// A malformed selectorsClipped count.
	return reasonInvalid
}
