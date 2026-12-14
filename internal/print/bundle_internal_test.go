package print

import (
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/objects"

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

// recomputedAnalysis is a ran offline result with one decided finding,
// notes that share a reason, and an adapter rejection.
func recomputedAnalysis() bundleview.Analysis {
	ctl := &objects.Ref{Group: "apps", Kind: "Deployment", Namespace: "kgateway-system", Name: "kgateway"}
	f := bundleview.RecomputedFinding{ID: "f1", Code: "KGWUI-005", Severity: "error", Install: "kgateway-system.kgateway",
		Resource: ctl, Message: "Controller not ready\x1b[31m", Detail: "0 of 1 ready",
		Evidence: []byte(`{"kind":"process","pod":"ctl-abc","waiting":"CrashLoopBackOff"}`)}
	return bundleview.Analysis{Recomputed: bundleview.Recomputed{
		Ran: true, Snellius: "v0.10.0", Now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Convergence: "unknown",
		Evaluated: bundleview.EvaluatedBranches,
		Installs: []bundleview.RecomputedInstall{{Install: "kgateway-system.kgateway", State: "unhealthy",
			Findings: []bundleview.RecomputedFinding{f},
			Branches: []bundleview.BranchOutcome{
				{Check: "controller pods", Branch: "not-ready", State: bundleview.BranchDecided},
				{Check: "stuck rollouts", Branch: "controller", State: bundleview.BranchCouldNotCheck, Reason: "status not current"},
				{Check: "xDS rejects", Branch: "gauge", State: bundleview.BranchCouldNotCheck, Reason: "not decided offline"},
				{Check: "backend status", Branch: "backend", State: bundleview.BranchCouldNotCheck, Reason: "not decided offline"},
			}}},
		Selection: &bundleview.Selection{Installs: []bundleview.SelectedInstall{
			{Namespace: "kgateway-system", Deployment: "kgateway", Chosen: "detected", Found: "kgateway-system.kgateway"}},
			Reason: "found ambiguous", Selected: 1, Decided: 0, Shortfall: 1},
		Coverage:          []bundleview.CoverageNote{{Input: "a", Reason: "no record"}, {Input: "b", Reason: "too old"}, {Input: "c", Reason: "no record"}},
		AdapterRejections: []bundleview.AdapterRejection{{Source: "widgets", Reason: "unknown collector"}},
	}}
}

// TestRecomputedText pins the "Findings recomputed offline" section: version
// and clock, evaluated branches, the finding with its evidence, the other
// branches as a count, the selection, notes grouped by reason, rejections.
func TestRecomputedText(t *testing.T) {
	b := &strings.Builder{}
	writeRecomputed(b, recomputedAnalysis().Recomputed)
	got := b.String()
	for _, want := range []string{
		"\nFINDINGS RECOMPUTED OFFLINE\n",
		"  Snellius v0.10.0 · now 2026-01-02 03:04:05 UTC · convergence unknown\n",
		"  Install kgateway-system.kgateway · state: unhealthy\n",
		"controller pods/not-ready  decided\n",
		"stuck rollouts/controller  could-not-check (status not current)\n",
		"    error  KGWUI-005  Deployment kgateway-system/kgateway  Controller not ready[31m\n",
		"      0 of 1 ready\n",
		`      Evidence: {"kind":"process","pod":"ctl-abc","waiting":"CrashLoopBackOff"}` + "\n",
		"    Other branches: 2 could not check\n",
		"  Selection: 1 selected, 0 decided, shortfall 1\n",
		"    kgateway-system/kgateway (detected, found kgateway-system.kgateway)\n",
		"    Detection facts not usable: found ambiguous\n",
		"  Snellius notes (not gaps): 3\n",
		"    no record (2)\n",
		"    too old (1)\n",
		"  Adapter rejections: 1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("control character not cleaned:\n%q", got)
	}
}

// TestRecomputedTextNotRun: a run that did not run says why, and nothing else.
func TestRecomputedTextNotRun(t *testing.T) {
	b := &strings.Builder{}
	writeRecomputed(b, bundleview.Recomputed{Error: "no capture end"})
	if got, want := b.String(), "\nFINDINGS RECOMPUTED OFFLINE\n  The offline run did not run (no capture end).\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestDifferencesText pins one line per difference, the compare state when
// not present, the clearance reason, and the not-compared and empty forms.
func TestDifferencesText(t *testing.T) {
	ctl := &objects.Ref{Group: "apps", Kind: "Deployment", Namespace: "kgateway-system", Name: "kgateway"}
	rec := func(state string) *bundleview.DifferenceEntry {
		return &bundleview.DifferenceEntry{Code: "KGWUI-005", Severity: "error", Resource: ctl, CompareState: state}
	}
	a := recomputedAnalysis()
	a.Recomputed.Compared = true
	a.Differences = []bundleview.Difference{
		{Class: "undecided-offline", Reason: bundleview.ReasonProducerNotStock, Recorded: rec("present")},
		{Class: "undecided-offline", Recorded: rec("unusable")},
		{Class: "new-offline", Recomputed: &bundleview.RecomputedFinding{Code: "KGWUI-021", Severity: "warning", Resource: ctl}},
		{Class: "changed", Recorded: rec("present"), Recomputed: &bundleview.RecomputedFinding{Code: "KGWUI-005", Severity: "warning"}},
	}
	b := &strings.Builder{}
	writeDifferences(b, a)
	got := b.String()
	for _, want := range []string{
		"\nDIFFERENCES (4)\n",
		"undecided-offline  KGWUI-005  Deployment kgateway-system/kgateway  recorded error  recomputed none  producer not stock\n",
		"undecided-offline  KGWUI-005  Deployment kgateway-system/kgateway  recorded error  recomputed none  compare unusable\n",
		"new-offline        KGWUI-021  Deployment kgateway-system/kgateway  recorded none   recomputed warning\n",
		"changed            KGWUI-005  Deployment kgateway-system/kgateway  recorded error  recomputed warning\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	for _, c := range []struct {
		name string
		edit func(*bundleview.Analysis)
		want string
	}{
		{"none", func(a *bundleview.Analysis) { a.Differences = []bundleview.Difference{} }, "\nDIFFERENCES (0)\n  None: the recorded and recomputed findings agree.\n"},
		{"not usable", func(a *bundleview.Analysis) { a.Recomputed.Compared, a.Differences = false, nil },
			"\nDIFFERENCES\n  Not compared: the check report is not usable.\n"},
		{"not run", func(a *bundleview.Analysis) { a.Recomputed = bundleview.Recomputed{}; a.Differences = nil },
			"\nDIFFERENCES\n  Not compared: the offline run did not run.\n"},
	} {
		a := recomputedAnalysis()
		a.Recomputed.Compared = true
		c.edit(&a)
		b := &strings.Builder{}
		writeDifferences(b, a)
		if got := b.String(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestDifferencesTextNoResource: rows without a resource end with the
// recorded (else recomputed) message, so two of them read apart; the cap
// line uses the rows' indent.
func TestDifferencesTextNoResource(t *testing.T) {
	a := recomputedAnalysis()
	a.Recomputed.Compared = true
	a.Recorded = bundleview.Recorded{Usable: true, Installs: []bundleview.RecordedInstall{{Findings: []bundleview.RecordedFinding{
		{Install: "i", ID: "x", Code: "KGWUI-008", Message: "Could not check xDS rejects"},
		{Install: "i", ID: "y", Code: "KGWUI-008", Message: "No access to pods\x1b[31m"},
	}}}}
	rec := func(id string) *bundleview.DifferenceEntry {
		return &bundleview.DifferenceEntry{Install: "i", ID: id, Code: "KGWUI-008", Severity: "info", CompareState: bundleview.CompareStateAbsent}
	}
	a.Differences = []bundleview.Difference{
		{Class: "undecided-offline", Recorded: rec("x")},
		{Class: "undecided-offline", Recorded: rec("y")},
		{Class: "new-offline", Recomputed: &bundleview.RecomputedFinding{Code: "KGWUI-008", Severity: "info", Message: "Recomputed note"}},
	}
	for range 20 {
		a.Differences = append(a.Differences, bundleview.Difference{Class: "undecided-offline", Recorded: rec("x")})
	}
	b := &strings.Builder{}
	writeDifferences(b, a)
	got := b.String()
	for _, want := range []string{
		`compare absent  "Could not check xDS rejects"` + "\n",
		`compare absent  "No access to pods[31m"` + "\n",
		`recomputed info  "Recomputed note"` + "\n",
		"\n  ... and 3 more; -o json lists all\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("control character not cleaned:\n%q", got)
	}
}
