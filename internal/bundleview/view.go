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
	// NotEvaluated names the evidence this version shows but does not decide
	// from (design §3.3).
	NotEvaluated []string `json:"notEvaluated"`
}

// New builds the analysis of b. It reads only the format metadata that
// kgwbundle.Read decoded; payload files go through the module's decoders.
func New(b *kgwbundle.Bundle) Analysis {
	return Analysis{
		Bundle:       newHeader(b.Manifest()),
		Coverage:     newCoverage(b, nil),
		NotEvaluated: notEvaluated(),
	}
}
