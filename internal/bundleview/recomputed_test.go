package bundleview

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/health"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/offline"

	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/kgwctl/internal/view"
)

// handMade is a whole format 1 bundle with a capture end, report as its
// recorded check report and installs as its selected installs.
func handMade(t *testing.T, report string, installs ...kgwbundle.Install) *kgwbundle.Bundle {
	t.Helper()
	m := baseManifest()
	m["start"], m["end"] = "2026-01-02T03:00:00Z", "2026-01-02T03:04:05Z"
	m["items"] = []map[string]any{checkItem(len(report))}
	if len(installs) > 0 {
		m["scope"] = map[string]any{"installs": installs}
	}
	return readArchive(t, m, map[string][]byte{kgwbundle.CheckPath: []byte(report)})
}

// fakeRun returns a result with installs and never runs Snellius.
func fakeRun(installs ...offline.InstallResult) Runner {
	return func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
		return &offline.Result{Snellius: "test", Convergence: "unknown", Installs: installs}, nil
	}
}

// noRejections drops the adapter rejections a hand-made bundle gets for the
// workload and install members it lacks, so a case tests one rule.
var noRejections = withInput(func(in *offline.Input) { in.Rejections = nil })

// runThen runs Snellius and then edits its result.
func runThen(edit func(*offline.Result)) Runner {
	return func(ctx context.Context, in offline.Input, o offline.Options) (*offline.Result, error) {
		r, err := offline.Run(ctx, in, o)
		if err == nil {
			edit(r)
		}
		return r, err
	}
}

// failRun is a runner that always fails.
func failRun(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
	return nil, errors.New("engine refused")
}

// errorFinding is a recomputed error finding of install id.
func errorFinding(id string) health.Finding {
	return health.Finding{ID: "f1", Code: "KGWUI-005", Slug: "controller-not-ready", Severity: health.SeverityError, Install: id,
		Resource: &objects.Ref{Group: "apps", Kind: "Deployment", Namespace: "a", Name: "ctl"}, Message: "not ready"}
}

// offlineGapsOf returns the offline gaps of c.
func offlineGapsOf(c Coverage) []Gap {
	var out []Gap
	for _, g := range c.Gaps {
		if g.Kind == GapOffline {
			out = append(out, g)
		}
	}
	return out
}

var selA, selB = kgwbundle.Install{Namespace: "a", Deployment: "ctl", Chosen: "detected"},
	kgwbundle.Install{Namespace: "b", Deployment: "ctl", Chosen: "detected"}

// TestRecomputedView: writer/clean shows the run in Recomputed, with every
// branch Snellius reports and an empty, present differences list.
func TestRecomputedView(t *testing.T) {
	b := readConformance(t, "writer/clean")
	a := New(b)
	r := a.Recomputed
	if !r.Ran || r.Error != "" || r.Snellius == "" || r.Convergence != "unknown" || !r.Now.Equal(b.Manifest().End) {
		t.Fatalf("recomputed = ran %v, error %q, snellius %q, convergence %q, now %v", r.Ran, r.Error, r.Snellius, r.Convergence, r.Now)
	}
	if !reflect.DeepEqual(r.Evaluated, EvaluatedBranches) {
		t.Errorf("evaluated = %v", r.Evaluated)
	}
	if len(r.Installs) != 1 || r.Installs[0].State == string(health.StateHealthy) {
		t.Fatalf("installs = %+v", r.Installs)
	}
	var decided, couldNot int
	for _, br := range r.Installs[0].Branches {
		switch br.State {
		case BranchDecided:
			decided++
		case BranchCouldNotCheck:
			couldNot++
		}
	}
	if decided != 2 || couldNot == 0 {
		t.Errorf("branches: %d decided, %d could not check; want 2 and some", decided, couldNot)
	}
	if s := r.Selection; s == nil || s.Selected != 1 || s.Decided != 1 || s.Shortfall != 0 {
		t.Errorf("selection = %+v", s)
	}
	if !r.Compared || a.Differences == nil || len(a.Differences) != 0 {
		t.Errorf("compared %v, differences %#v; want compared with none", r.Compared, a.Differences)
	}
	out, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"differences":[]`) || !strings.Contains(string(out), `"recomputed":{"ran":true`) {
		t.Errorf("JSON lacks recomputed or an empty differences list:\n%s", out)
	}
}

// TestRecomputedNotCompared: without a usable report differences is omitted.
func TestRecomputedNotCompared(t *testing.T) {
	a := New(handMade(t, `{"not":"a report"}`, selA), WithRunner(fakeRun()))
	if a.Recomputed.Compared || a.Differences != nil {
		t.Errorf("compared %v, differences %#v; want neither", a.Recomputed.Compared, a.Differences)
	}
	out, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"differences"`) {
		t.Errorf("JSON has differences:\n%s", out)
	}
}

// TestRecomputedNotRun: a run that did not run shows its error and no result.
func TestRecomputedNotRun(t *testing.T) {
	a := New(readConformance(t, "writer/clean"), WithRunner(failRun))
	r := a.Recomputed
	if r.Ran || r.Error != "engine refused" || r.Selection != nil || r.Installs == nil || len(r.Installs) != 0 || a.Differences != nil {
		t.Errorf("recomputed = %+v, differences %#v", r, a.Differences)
	}
}

// TestRecomputedFinding maps a finding through the check evidence
// projection, with its compare data and no next steps.
func TestRecomputedFinding(t *testing.T) {
	f := errorFinding("a.ctl")
	f.Detail = "0 of 1 ready"
	f.Facts = &health.ProcessEvidence{Pod: "ctl-abc", Waiting: "CrashLoopBackOff"}
	f.Compare = &health.CompareData{Key: "k1", Reason: "crash-loop"}
	got := recomputedFinding(&f)
	want := RecomputedFinding{ID: "f1", Code: "KGWUI-005", Slug: "controller-not-ready", Severity: "error", Install: "a.ctl",
		Resource: f.Resource, Message: "not ready", Detail: "0 of 1 ready", Evidence: view.Evidence(f.Facts, view.Redactor{}),
		Compare: &view.Compare{Key: "k1", Reason: "crash-loop"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("finding =\n%+v\nwant\n%+v", got, want)
	}
	if string(got.Evidence) != `{"kind":"process","pod":"ctl-abc","waiting":"CrashLoopBackOff"}` {
		t.Errorf("evidence = %s", got.Evidence)
	}
}

// TestSelectionNoneSelected: a run with nothing selected shows an empty
// installs list, not null, in JSON and YAML.
func TestSelectionNoneSelected(t *testing.T) {
	a := New(handMade(t, checkReport), WithRunner(fakeRun()))
	b, err := json.Marshal(a.Recomputed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"selection":{"installs":[]`) {
		t.Errorf("JSON selection: %s", b)
	}
	y, err := yaml.Marshal(a.Recomputed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(y), "selection:\n  decided: 0\n  installs: []\n") {
		t.Errorf("YAML selection:\n%s", y)
	}
}

// TestRecomputedFindingRedacted: message and detail are redacted as check
// redacts them.
func TestRecomputedFindingRedacted(t *testing.T) {
	f := errorFinding("a.ctl")
	f.Message, f.Detail = "dial tcp 10.0.0.1:6443: refused", "see https://10.0.0.1:6443/api"
	got := recomputedFinding(&f)
	if got.Message != view.Redact(f.Message) || got.Detail != view.Redact(f.Detail) || strings.Contains(got.Message+got.Detail, "10.0.0.1") {
		t.Errorf("message %q, detail %q", got.Message, got.Detail)
	}
}

// TestDifferenceView shows the recorded entry with its compare state and
// kgwctl's reason for a cleared finding it does not clear.
func TestDifferenceView(t *testing.T) {
	f := errorFinding("a.ctl")
	for _, tc := range []struct {
		key, state string
	}{{"k1", "present"}, {"", "absent"}, {unusableKey, "unusable"}} {
		d := differenceOf(OfflineDifference{Difference: offline.Difference{Class: offline.UndecidedOffline, Key: "k1",
			Recorded: &offline.Recorded{Install: "a.ctl", ID: "r1", Code: "KGWUI-005", Key: tc.key, Severity: health.SeverityWarning}, Recomputed: &f},
			Reason: ReasonProducerNotStock})
		if d.Class != "undecided-offline" || d.Reason != ReasonProducerNotStock || d.Key != "k1" || d.Recomputed == nil ||
			d.Recorded == nil || d.Recorded.CompareState != tc.state || d.Recorded.Severity != "warning" {
			t.Errorf("key %q: difference = %+v, recorded %+v", tc.key, d, d.Recorded)
		}
	}
}

// TestNotEvaluated: offline-checks while the run did not run, else
// offline-branches-unsupported in its place.
func TestNotEvaluated(t *testing.T) {
	ran := New(readConformance(t, "writer/clean")).NotEvaluated
	failed := New(readConformance(t, "writer/clean"), WithRunner(failRun)).NotEvaluated
	if !slices.Contains(ran, "offline-branches-unsupported") || slices.Contains(ran, "offline-checks") {
		t.Errorf("ran: %v", ran)
	}
	if !slices.Contains(failed, "offline-checks") || slices.Contains(failed, "offline-branches-unsupported") {
		t.Errorf("not run: %v", failed)
	}
	if ran[0] != "offline-branches-unsupported" || len(ran) != len(failed) {
		t.Errorf("ran %v, not run %v: want the same list with the first value replaced", ran, failed)
	}
}

// TestOfflineExit applies design §15.6 rows 2 and 3 to the offline run.
func TestOfflineExit(t *testing.T) {
	d, c := BranchDecided, BranchCouldNotCheck
	withError := func(in offline.InstallResult) offline.InstallResult {
		in.Findings = []health.Finding{errorFinding(in.Install)}
		return in
	}
	warning := report(install(`{"error":0,"warning":1,"info":0}`, finding("warning")))
	clean := func(t *testing.T) *kgwbundle.Bundle { return readConformance(t, "writer/clean") }
	for _, tc := range []struct {
		name    string
		bundle  func(t *testing.T) *kgwbundle.Bundle
		opts    []Option
		want    int
		verdict string
		gaps    []Gap
		// all checks every gap, not only the offline ones.
		all bool
	}{
		{name: "clean", bundle: clean, want: 0, verdict: VerdictComplete, all: true},
		{name: "recomputed error, no usable report", want: 1, verdict: VerdictIncomplete,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return handMade(t, `{"not":"a report"}`, selA) },
			opts:   []Option{noRejections, WithRunner(fakeRun(withError(decidedInstall("a.ctl", d, d))))}},
		{name: "recomputed error beside a 4c.3 gap", want: 1, verdict: VerdictIncomplete,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return readConformance(t, "writer/reader-role-only") },
			opts: []Option{WithRunner(runThen(func(r *offline.Result) {
				r.Installs[0].Findings = append(r.Installs[0].Findings, errorFinding(r.Installs[0].Install))
			}))}},
		{name: "offline gap alone", bundle: clean, opts: []Option{WithRunner(failRun)}, want: 2, verdict: VerdictIncomplete, all: true,
			gaps: []Gap{{Kind: GapOffline, Subject: GapSubjectRun, Reason: "engine refused"}}},
		{name: "recorded warning beside the run gap", want: 1, verdict: VerdictIncomplete,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return withCheck(t, warning) },
			gaps:   []Gap{{Kind: GapOffline, Subject: GapSubjectRun, Reason: ReasonNoCaptureEnd}}},
		{name: "the only selected install could not check a branch", bundle: clean, want: 2, verdict: VerdictIncomplete, all: true,
			opts: []Option{WithRunner(runThen(func(r *offline.Result) {
				for i, b := range r.Installs[0].Branches {
					if b.Check == "controller pods" && b.Branch == "not-ready" {
						r.Installs[0].Branches[i].State, r.Installs[0].Branches[i].Reason = c, "controller Deployment rejected"
					}
				}
			}))},
			gaps: []Gap{{Kind: GapOffline, Subject: GapSubjectSelection, Reason: "controller Deployment rejected", Count: 1}}},
		{name: "zero result installs", want: 2, verdict: VerdictIncomplete, all: true,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return handMade(t, checkReport, selA) },
			opts:   []Option{noRejections, WithRunner(fakeRun())},
			gaps:   []Gap{{Kind: GapOffline, Subject: GapSubjectSelection, Reason: reasonShortfall, Count: 1}}},
		{name: "two selections, one decided result", want: 2, verdict: VerdictIncomplete, all: true,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return handMade(t, checkReport, selA, selB) },
			opts:   []Option{noRejections, WithRunner(fakeRun(decidedInstall("a.ctl", d, d)))},
			gaps:   []Gap{{Kind: GapOffline, Subject: GapSubjectSelection, Reason: reasonShortfall, Count: 1}}},
		{name: "one selection, one decided result and a competitor that could not check", want: 0, verdict: VerdictComplete, all: true,
			bundle: func(t *testing.T) *kgwbundle.Bundle { return handMade(t, checkReport, selA) },
			opts:   []Option{noRejections, WithRunner(fakeRun(decidedInstall("a.ctl", d, d), decidedInstall("b.ctl", c, c)))}},
		{name: "adapter rejection on an otherwise complete input", bundle: clean, want: 2, verdict: VerdictIncomplete, all: true,
			opts: []Option{withInput(func(in *offline.Input) {
				in.Rejections = append(in.Rejections, offline.Rejection{Source: "logs/x.log", Reason: "test", NoObject: true})
			})},
			gaps: []Gap{{Kind: GapOffline, Subject: GapSubjectAdapterRejections, Reason: reasonRejected, Count: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New(tc.bundle(t), tc.opts...)
			if got := a.ExitCode(); got != tc.want {
				t.Errorf("exit = %d, want %d; gaps %+v", got, tc.want, a.Coverage.Gaps)
			}
			if a.Coverage.Verdict != tc.verdict {
				t.Errorf("verdict = %s, want %s", a.Coverage.Verdict, tc.verdict)
			}
			got := offlineGapsOf(a.Coverage)
			if tc.all {
				got = a.Coverage.Gaps
				if len(got) == 0 {
					got = nil
				}
			}
			if !reflect.DeepEqual(got, tc.gaps) {
				t.Errorf("gaps = %+v, want %+v", got, tc.gaps)
			}
		})
	}
}

// TestRecordedFindingStillCounts: a recorded finding the run clears or
// leaves undecided still counts for the exit code (design §15.6).
func TestRecordedFindingStillCounts(t *testing.T) {
	a := New(readConformance(t, "writer/check-compare"), WithRunner(runThen(func(r *offline.Result) {
		for i := range r.Installs {
			r.Installs[i].Findings = nil
		}
	})))
	if a.Recomputed.HasFinding() || len(a.Differences) == 0 {
		t.Fatalf("want no recomputed finding and some difference; differences %+v", a.Differences)
	}
	for _, d := range a.Differences {
		if d.Class != string(offline.ClearedOffline) && d.Class != string(offline.UndecidedOffline) {
			t.Errorf("difference class %s", d.Class)
		}
	}
	if got := a.ExitCode(); got != 1 {
		t.Errorf("exit = %d, want 1", got)
	}
}

// exit43 is each conformance fixture's 4c.3 exit code (before the offline
// recompute joined the exit rule).
var exit43 = map[string]int{
	"writer/bounded-manifest": 2, "writer/check-compare": 1, "writer/clean": 0, "writer/contract-024-control": 0,
	"writer/contract-024": 1, "writer/cut-manifest": 2, "writer/downstream-collector": 0, "writer/dropped-oversize-dump": 2,
	"writer/dump-too-deep": 2, "writer/dump-with-redactions": 0, "writer/dump-without-route-section": 0,
	"writer/identity-changed": 2, "writer/install-disjoint": 1, "writer/install-input-unavailable": 2,
	"writer/install-match-all-competitor": 0, "writer/install-mid-rollout": 0, "writer/install-overlap-other-names": 0,
	"writer/install-overlap-same-names": 1, "writer/install-pod-other-watch": 0, "writer/install-pods-outside-watch": 0,
	"writer/install-provider-scope": 0, "writer/install-rejected-candidate": 0, "writer/install-selector-clipped": 0,
	"writer/install-selector-omitted": 0, "writer/listener-earlier-section-malformed": 0, "writer/listener-error-state": 1,
	"writer/listener-last-section-fails": 2, "writer/listener-malformed-and-error-state": 1, "writer/listener-null-entries": 2,
	"writer/listener-section-empty": 0, "writer/listener-section-missing": 2, "writer/listener-section-undecodable": 2,
	"writer/no-endpoints": 0, "writer/outside-bound": 0, "writer/partial-discovery": 2, "writer/proxy-inventory-failed": 2,
	"writer/proxy-list-empty": 0, "writer/reader-role-only": 2, "writer/rejected-listener": 1, "writer/truncated-ok-log": 2,
	"writer/v0.1.1": 2, "writer/v0.2.x": 0,
	"reader/outside-bound-cut": 2, "reader/refused-members": 2, "payload/deep-json": 2, "payload/yaml-aliases": 2,
}

// TestExitCodesUnchanged: every conformance fixture keeps its 4c.3 exit code,
// except writer/downstream-collector, whose controller no result decides.
func TestExitCodesUnchanged(t *testing.T) {
	root := filepath.Dir(fixtureDir(t))
	seen := 0
	for _, dir := range []string{"writer", "reader", "payload"} {
		names, err := filepath.Glob(filepath.Join(root, dir, "*.tar.gz"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			rel := dir + "/" + strings.TrimSuffix(filepath.Base(n), ".tar.gz")
			seen++
			t.Run(rel, func(t *testing.T) {
				want, ok := exit43[rel]
				if !ok {
					t.Fatalf("no 4c.3 exit code for %s", rel)
				}
				a := New(readConformance(t, rel))
				if rel == "writer/downstream-collector" {
					want = 2
					if !slices.ContainsFunc(a.Coverage.Gaps, func(g Gap) bool { return g.Kind == GapOffline && g.Subject == GapSubjectSelection }) {
						t.Errorf("no selection gap: %+v", a.Coverage.Gaps)
					}
				}
				if got := a.ExitCode(); got != want {
					t.Errorf("exit = %d, want %d; gaps %+v", got, want, offlineGapsOf(a.Coverage))
				}
			})
		}
	}
	if seen != len(exit43) {
		t.Errorf("%d fixtures, %d in the table", seen, len(exit43))
	}
}
