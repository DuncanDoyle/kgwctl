package print

import (
	"testing"

	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
)

// TestAnalysisSummaryRecomputed: the closing line counts recomputed warning
// and error findings, so an exit 1 from one never reads "No findings".
func TestAnalysisSummaryRecomputed(t *testing.T) {
	finding := func(sev string) bundleview.RecomputedFinding { return bundleview.RecomputedFinding{Severity: sev} }
	a := bundleview.Analysis{Coverage: bundleview.Coverage{Verdict: bundleview.VerdictComplete},
		Recomputed: bundleview.Recomputed{Ran: true, Installs: []bundleview.RecomputedInstall{
			{Findings: []bundleview.RecomputedFinding{finding("error"), finding("info")}},
			{Findings: []bundleview.RecomputedFinding{finding("warning")}},
		}}}
	if got, want := analysisSummary(a), "2 recomputed findings; coverage complete."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	a.Recomputed.Installs = a.Recomputed.Installs[1:]
	a.Recorded = bundleview.Recorded{Usable: true, Counts: bundleview.Counts{Error: 1}}
	if got, want := analysisSummary(a), "1 recorded finding, 1 recomputed finding; coverage complete."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}
