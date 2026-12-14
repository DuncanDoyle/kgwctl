// Package bundleview builds the BundleAnalysis view of a support bundle that
// the kgwbundle module has read. It works only from the archive: it makes no
// Kubernetes API request and needs no kubeconfig.
package bundleview

import "github.com/DuncanDoyle/kgwbundle"

// Analysis is the BundleAnalysis view of one bundle (design §6.3). Each
// section is a field with its §6.3 JSON name; coverage, the recorded check
// report and the proxies join Bundle as their own fields.
type Analysis struct {
	// Bundle is the header: format, producer, capture window and scope (R4).
	Bundle Header `json:"bundle"`
	// Coverage is what the bundle holds and lacks, and its verdict (R6, R7).
	Coverage Coverage `json:"coverage"`
	// Recorded is the check report saved at capture (R8, R9).
	Recorded Recorded `json:"recorded"`
	// Proxies are the inventoried proxy replicas, in manifest order (R10, R11).
	Proxies []Proxy `json:"proxies"`
	// NotEvaluated names the evidence this version shows but does not decide
	// from (design §3.3).
	NotEvaluated []string `json:"notEvaluated"`
	// Recomputed is the offline recompute on the stock registry (design §15.5).
	Recomputed Recomputed `json:"recomputed"`
	// Differences compare the recorded and recomputed findings: nil, so
	// omitted, when the comparison did not run; empty when nothing differs.
	Differences []Difference `json:"differences,omitzero"`

	// offline is the offline recompute as Snellius returned it.
	offline Offline
}

// New builds the analysis of b. It reads only the format metadata that
// kgwbundle.Read decoded; payload files go through the module's decoders.
// It also runs Snellius offline on b with the stock registry (design §15.2).
func New(b *kgwbundle.Bundle, opts ...Option) Analysis {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	// Proxies come first: their listener evidence gaps are coverage gaps.
	proxies, replicaGaps := newProxies(b)
	rec := decodeRecorded(b)
	off := newOffline(b, rec, o)
	// The offline gaps come last, and the verdict only after them.
	cov := newCoverageFrom(b, replicaGaps, rec)
	cov.Gaps = append(cov.Gaps, offlineGaps(off)...)
	cov.finish()
	return Analysis{
		Bundle:       newHeader(b.Manifest()),
		Coverage:     cov,
		Recorded:     rec.r,
		Proxies:      proxies,
		NotEvaluated: notEvaluated(off.Ran),
		Recomputed:   recomputedOf(off),
		Differences:  differencesOf(off),
		offline:      off,
	}
}

// Offline returns the offline recompute of the bundle.
func (a Analysis) Offline() Offline { return a.offline }

// HasFinding reports whether the evaluated evidence has a finding of
// severity warning or error: in the recorded report, in the offline
// recompute, or a listener with Envoy error details (design §3.3 row 2,
// §15.6). A recorded finding the run clears still counts.
func (a Analysis) HasFinding() bool {
	if a.Recorded.HasFinding() || a.Recomputed.HasFinding() {
		return true
	}
	for _, p := range a.Proxies {
		if p.HasListenerError() {
			return true
		}
	}
	return false
}

// ExitCode is the exit code of design §3.3 for a readable bundle: 1 for a
// finding, even beside a gap; else 2 for a gap; else 0.
func (a Analysis) ExitCode() int {
	switch {
	case a.HasFinding():
		return 1
	case a.Coverage.Verdict != VerdictComplete:
		return 2
	}
	return 0
}
