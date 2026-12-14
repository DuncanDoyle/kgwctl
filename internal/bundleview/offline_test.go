package bundleview

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/health"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/offline"
)

// TestEvaluatedSetPinned: on writer/clean the decided branches are exactly
// the evaluated ones, so a Snellius bump that promotes a branch fails here.
func TestEvaluatedSetPinned(t *testing.T) {
	o := New(readConformance(t, "writer/clean")).Offline()
	if !o.Ran {
		t.Fatalf("offline run did not run: %s", o.Error)
	}
	var decided []Branch
	for _, in := range o.Result.Installs {
		for _, b := range in.Branches {
			if b.State == BranchDecided {
				decided = append(decided, Branch{Check: b.Check, Branch: b.Branch})
			}
		}
	}
	want := []Branch{{"controller pods", "not-ready"}, {"stuck rollouts", "controller"}}
	if !reflect.DeepEqual(EvaluatedBranches, want) {
		t.Errorf("EvaluatedBranches = %v, want %v", EvaluatedBranches, want)
	}
	if !reflect.DeepEqual(decided, want) {
		t.Errorf("decided on writer/clean = %v, want %v", decided, want)
	}
	if s := o.Selection; s.Selected != 1 || s.Decided != 1 || s.Shortfall != 0 {
		t.Errorf("selection = %+v, want one selected and decided", s)
	}
	// writer/clean has a usable report with no findings and a decided run: nothing differs.
	if !o.Compared || len(o.Differences) != 0 {
		t.Errorf("compared = %v, differences = %+v", o.Compared, o.Differences)
	}
}

// TestOfflineNoCaptureEnd: without a capture end Run is never called.
func TestOfflineNoCaptureEnd(t *testing.T) {
	called := false
	run := func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
		called = true
		return &offline.Result{}, nil
	}
	o := New(readManifest(t, map[string]any{"formatVersion": 1}), WithRunner(run)).Offline()
	if called || o.Ran || o.Error != ReasonNoCaptureEnd {
		t.Errorf("called = %v, offline = %+v, want no run with %q", called, o, ReasonNoCaptureEnd)
	}
}

// TestOfflineRunError: a runner error is the run gap with its reason.
func TestOfflineRunError(t *testing.T) {
	run := func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
		return nil, errors.New("engine refused")
	}
	a := New(readConformance(t, "writer/clean"), WithRunner(run))
	o := a.Offline()
	if o.Ran || o.Result != nil || !strings.Contains(o.Error, "engine refused") || o.Compared {
		t.Errorf("offline = %+v, want the run gap with the error", o)
	}
	// The 4c.3 sections stay; the run gap alone exits 2.
	if !a.Recorded.Usable || a.ExitCode() != 2 {
		t.Errorf("recorded usable = %v, exit = %d", a.Recorded.Usable, a.ExitCode())
	}
}

// TestOfflineRunPanic: a panic in the runner is recovered as the run gap.
func TestOfflineRunPanic(t *testing.T) {
	run := func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
		panic("index out of range")
	}
	o := New(readConformance(t, "writer/clean"), WithRunner(run)).Offline()
	if o.Ran || !strings.Contains(o.Error, "panic") || !strings.Contains(o.Error, "index out of range") {
		t.Errorf("offline = %+v, want the run gap naming the panic", o)
	}
}

// TestOfflinePanicAfterRun: a panic after Run, in selection, comparison or
// clearance, is the run gap too.
func TestOfflinePanicAfterRun(t *testing.T) {
	b := readConformance(t, "writer/clean")
	o := newOffline(b, decodeRecorded(b), options{afterRun: func() { panic("after the run") }})
	if o.Ran || o.Result != nil || o.Compared || o.Differences != nil || !strings.Contains(o.Error, "after the run") {
		t.Errorf("offline = %+v, want only the run gap", o)
	}
}

// TestOfflineStockOptions: the run gets no registry and no pinned install.
func TestOfflineStockOptions(t *testing.T) {
	var got offline.Options
	got.Pinned = "unset"
	run := func(ctx context.Context, in offline.Input, o offline.Options) (*offline.Result, error) {
		got = o
		return offline.Run(ctx, in, o)
	}
	New(readConformance(t, "writer/clean"), WithRunner(run))
	if got != (offline.Options{}) {
		t.Errorf("options = %+v, want zero", got)
	}
}

// TestRecordedAdapter maps each compare state to offline.Recorded.
func TestRecordedAdapter(t *testing.T) {
	ref := &kgwbundle.ResourceRef{Group: "apps", Kind: "Deployment", Namespace: "kgateway-system", Name: "kgateway"}
	key := `["kgateway-system.kgateway","KGWUI-005","not-ready","apps","Deployment","kgateway-system","kgateway",""]`
	f := func(id string, st kgwbundle.CompareState, k, r string) kgwbundle.RecordedFinding {
		return kgwbundle.RecordedFinding{Install: "kgateway-system.kgateway", ID: id, Code: "KGWUI-005", Severity: "error",
			Resource: ref, CompareState: st, CompareKey: k, CompareReason: r}
	}
	// A current report: one present, one absent, one unusable finding.
	rep := kgwbundle.CheckReport{Installs: []kgwbundle.CheckInstall{{ID: "kgateway-system.kgateway", Findings: []kgwbundle.RecordedFinding{
		f("present", kgwbundle.ComparePresent, key, "not-ready"),
		f("absent", kgwbundle.CompareAbsent, "", ""),
		f("unusable", kgwbundle.CompareUnusable, "", ""),
	}}}}
	got := recordedOf(rep)
	oref := &objects.Ref{Group: "apps", Kind: "Deployment", Namespace: "kgateway-system", Name: "kgateway"}
	base := offline.Recorded{Install: "kgateway-system.kgateway", Code: "KGWUI-005", Severity: health.Severity("error"), Resource: oref}
	want := []offline.Recorded{base, base, base}
	want[0].ID, want[0].Key, want[0].Reason = "present", key, "not-ready"
	want[1].ID = "absent"
	want[2].ID, want[2].Key = "unusable", unusableKey
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("recordedOf =\n%+v\nwant\n%+v", got, want)
	}
	// The token never parses as a comparison key, so the entry takes no legacy match.
	d := offline.Compare(got[2:], &offline.Result{})
	if len(d) != 1 || d[0].Key != "" || d[0].Class != offline.UndecidedOffline {
		t.Errorf("Compare(unusable) = %+v, want undecided-offline with no key", d)
	}
	// An absent finding takes the legacy match: its key is the subject's.
	if d := offline.Compare(got[1:2], &offline.Result{}); len(d) != 1 || d[0].Key != key {
		t.Errorf("Compare(absent) = %+v, want key %s", d, key)
	}
	// A state the adapter does not know never takes the legacy match.
	odd := recordedOf(kgwbundle.CheckReport{Installs: []kgwbundle.CheckInstall{{Findings: []kgwbundle.RecordedFinding{
		f("future", kgwbundle.CompareState("future"), key, "not-ready"), f("empty", "", "", "")}}}})
	for _, r := range odd {
		if r.Key != unusableKey || r.Reason != "" {
			t.Errorf("state of %s: key %q reason %q, want the unusable token", r.ID, r.Key, r.Reason)
		}
	}
	// A finding without a resource keeps a nil resource.
	nores := recordedOf(kgwbundle.CheckReport{Installs: []kgwbundle.CheckInstall{{Findings: []kgwbundle.RecordedFinding{{ID: "x"}}}}})
	if len(nores) != 1 || nores[0].Resource != nil {
		t.Errorf("no resource: %+v", nores)
	}
}

// decidedInstall is a result install whose evaluated branches have the given states.
func decidedInstall(id, ctrl, rollout string) offline.InstallResult {
	return offline.InstallResult{Install: id, Branches: []offline.BranchOutcome{
		{Check: "controller pods", Branch: "not-ready", State: ctrl},
		{Check: "stuck rollouts", Branch: "controller", State: rollout},
		{Check: "stuck rollouts", Branch: "proxy", State: BranchCouldNotCheck},
	}}
}

// TestSelectionCoverage counts result installs that decided both evaluated
// branches against the selected installs (design §15.3).
func TestSelectionCoverage(t *testing.T) {
	d, c := BranchDecided, BranchCouldNotCheck
	sel := func(ns, dep string) kgwbundle.Install {
		return kgwbundle.Install{Namespace: ns, Deployment: dep, Chosen: "detected"}
	}
	found := func(id, ns, dep string) kgwbundle.FoundInstall {
		return kgwbundle.FoundInstall{ID: id, Namespace: ns, Deployment: dep}
	}
	a, b := sel("a", "ctl"), sel("b", "ctl")
	for _, tc := range []struct {
		name       string
		selected   []kgwbundle.Install
		found      []kgwbundle.FoundInstall
		guaranteed bool
		reason     kgwbundle.Reason
		installs   []offline.InstallResult
		want       Selection
	}{
		{name: "one selection, one decided result", selected: []kgwbundle.Install{a}, found: []kgwbundle.FoundInstall{found("a.ctl", "a", "ctl")},
			guaranteed: true, installs: []offline.InstallResult{decidedInstall("a.ctl", d, d)},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected", Found: "a.ctl"}}, Selected: 1, Decided: 1}},
		{name: "zero results", selected: []kgwbundle.Install{a}, guaranteed: true, found: []kgwbundle.FoundInstall{found("a.ctl", "a", "ctl")},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected", Found: "a.ctl"}}, Selected: 1, Shortfall: 1}},
		{name: "two selections, one decided result", selected: []kgwbundle.Install{a, b}, guaranteed: true,
			found:    []kgwbundle.FoundInstall{found("a.ctl", "a", "ctl"), found("b.ctl", "b", "ctl")},
			installs: []offline.InstallResult{decidedInstall("a.ctl", d, d), decidedInstall("b.ctl", d, c)},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected", Found: "a.ctl"},
				{Namespace: "b", Deployment: "ctl", Chosen: "detected", Found: "b.ctl"}}, Selected: 2, Decided: 1, Shortfall: 1}},
		{name: "pinned selection with a competitor that could not check", selected: []kgwbundle.Install{{Namespace: "a", Deployment: "ctl", Chosen: "flag"}},
			guaranteed: true, found: []kgwbundle.FoundInstall{found("a.ctl", "a", "ctl"), found("b.ctl", "b", "ctl")},
			installs: []offline.InstallResult{decidedInstall("a.ctl", d, d), decidedInstall("b.ctl", c, c)},
			want:     Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "flag", Found: "a.ctl"}}, Selected: 1, Decided: 1}},
		{name: "ambiguous found IDs", selected: []kgwbundle.Install{a}, guaranteed: true, reason: kgwbundle.ReasonFoundAmbiguous,
			found:    []kgwbundle.FoundInstall{found("x", "a", "ctl"), found("x", "b", "ctl")},
			installs: []offline.InstallResult{decidedInstall("x", d, d)},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected", Found: "x"}},
				Reason: string(kgwbundle.ReasonFoundAmbiguous), Selected: 1, Decided: 1}},
		{name: "legacy bundle", selected: []kgwbundle.Install{a}, reason: kgwbundle.ReasonNotGuaranteed,
			installs: []offline.InstallResult{decidedInstall("a.ctl", d, d)},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected"}},
				Reason: string(kgwbundle.ReasonNotGuaranteed), Selected: 1, Decided: 1}},
		{name: "a decided result without its branch list counts nothing", selected: []kgwbundle.Install{a}, reason: kgwbundle.ReasonNotGuaranteed,
			installs: []offline.InstallResult{{Install: "a.ctl"}},
			want: Selection{Installs: []SelectedInstall{{Namespace: "a", Deployment: "ctl", Chosen: "detected"}},
				Reason: string(kgwbundle.ReasonNotGuaranteed), Selected: 1, Shortfall: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := selectionOf(tc.selected, tc.found, tc.guaranteed, tc.reason, &offline.Result{Installs: tc.installs})
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("selection =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// TestSelectionFromBundle reads the selection from writer/clean's manifest.
func TestSelectionFromBundle(t *testing.T) {
	s := New(readConformance(t, "writer/clean")).Offline().Selection
	if len(s.Installs) != 1 || s.Installs[0].Found == "" || s.Reason != "" {
		t.Errorf("selection = %+v, want one selected install with its found ID", s)
	}
}

// TestClearanceProducer applies design §15.2 step 4 to each cleared finding.
func TestClearanceProducer(t *testing.T) {
	const stockModule = "github.com/DuncanDoyle/kgwctl"
	stock := &kgwbundle.Producer{Kgwctl: "v0.3.0", Snellius: "v0.10.0", Module: stockModule, Registry: kgwbundle.RegistryStock}
	with := func(f func(p *kgwbundle.Producer)) *kgwbundle.Producer {
		p := *stock
		f(&p)
		return &p
	}
	report := func(p *kgwbundle.Producer, uid string) kgwbundle.CheckReport {
		return kgwbundle.CheckReport{Producer: p, Installs: []kgwbundle.CheckInstall{{ID: "ns.ctl", Namespace: "ns", Name: "ctl", UID: uid}}}
	}
	rec := &offline.Recorded{Install: "ns.ctl", Code: "KGWUI-005"}
	diffs := []offline.Difference{
		{Class: offline.ClearedOffline, Key: "k1", Recorded: rec},
		{Class: offline.Changed, Key: "k2", Recorded: rec},
		{Class: offline.UndecidedOffline, Recorded: rec},
		{Class: offline.NewOffline, Key: "k3"},
	}
	assessed := func(ns, name string) string {
		if ns == "ns" && name == "ctl" {
			return "uid-1"
		}
		return ""
	}
	for _, tc := range []struct {
		name   string
		rep    kgwbundle.CheckReport
		assess func(ns, name string) string
		want   string // the cleared entry's reason; "" keeps it cleared
	}{
		{"stock with the same UID", report(stock, "uid-1"), assessed, ""},
		{"registry custom", report(with(func(p *kgwbundle.Producer) { p.Registry = kgwbundle.RegistryCustom }), "uid-1"), assessed, ReasonProducerNotStock},
		{"another module", report(with(func(p *kgwbundle.Producer) { p.Module = "example.com/downstream" }), "uid-1"), assessed, ReasonProducerNotStock},
		{"module unknown", report(with(func(p *kgwbundle.Producer) { p.Module = kgwbundle.Unknown }), "uid-1"), assessed, ReasonProducerNotStock},
		{"registry unknown", report(with(func(p *kgwbundle.Producer) { p.Registry = kgwbundle.Unknown }), "uid-1"), assessed, ReasonProducerNotStock},
		{"no producer", report(nil, "uid-1"), assessed, ReasonProducerNotStock},
		{"stock with another UID", report(stock, "uid-2"), assessed, ReasonSubjectNotSame},
		{"stock without uid", report(stock, kgwbundle.Unknown), assessed, ReasonSubjectUIDNotRecorded},
		{"stock with an empty uid", report(stock, ""), assessed, ReasonSubjectUIDNotRecorded},
		{"no archived controller copy", report(stock, "uid-1"), func(string, string) string { return "" }, ReasonSubjectUIDNotRecorded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := clearance(diffs, tc.rep, tc.assess)
			wantClass := offline.ClearedOffline
			if tc.want != "" {
				wantClass = offline.UndecidedOffline
			}
			if got[0].Class != wantClass || got[0].Reason != tc.want || got[0].Key != "k1" {
				t.Errorf("cleared entry = %+v, want %s with reason %q", got[0], wantClass, tc.want)
			}
			// The other classes are Snellius's, untouched.
			for i, d := range got[1:] {
				if d.Difference != diffs[i+1] || d.Reason != "" {
					t.Errorf("entry %d = %+v, want %+v untouched", i+1, d, diffs[i+1])
				}
			}
		})
	}
	// Two recorded installs with one ID: the subject is not known.
	dup := report(stock, "uid-1")
	dup.Installs = append(dup.Installs, kgwbundle.CheckInstall{ID: "ns.ctl", Namespace: "ns", Name: "ctl", UID: "uid-1"})
	if got := clearance(diffs[:1], dup, assessed); got[0].Reason != ReasonSubjectUIDNotRecorded {
		t.Errorf("duplicate install ID: %+v", got[0])
	}
}

// TestAssessedUID reads the UID of the archived controller copy.
func TestAssessedUID(t *testing.T) {
	b := readConformance(t, "writer/clean")
	in := b.Manifest().Scope.Installs
	if len(in) != 1 {
		t.Fatalf("installs = %+v", in)
	}
	uid := assessedUID(b)(in[0].Namespace, in[0].Deployment)
	if uid == "" || !slices.ContainsFunc(b.Manifest().Scope.Found, func(f kgwbundle.FoundInstall) bool { return f.UID == uid }) {
		t.Errorf("assessed UID = %q, want the found Deployment's UID", uid)
	}
	if got := assessedUID(b)(in[0].Namespace, "missing"); got != "" {
		t.Errorf("missing copy: %q", got)
	}
}
