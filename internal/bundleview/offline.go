package bundleview

import (
	"context"
	"fmt"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/health"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/offline"
	"github.com/DuncanDoyle/snellius/pkg/offline/frombundle"

	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// Branch names one branch of one check, as offline.BranchOutcome does.
type Branch struct {
	Check  string `json:"check"`
	Branch string `json:"branch"`
}

// EvaluatedBranches are the offline branches this version evaluates (design
// §15.4): KGWUI-005 and the controller case of KGWUI-021. Review the list on
// each Snellius bump, with a fixture for each newly promoted branch.
var EvaluatedBranches = []Branch{{"controller pods", "not-ready"}, {"stuck rollouts", "controller"}}

// Branch outcome states of offline.BranchOutcome.
const (
	BranchDecided       = "decided"
	BranchCouldNotCheck = "could-not-check"
)

// Reasons this package gives the offline run and its differences.
const (
	// ReasonNoCaptureEnd: the manifest records no capture end, so Run is not called.
	ReasonNoCaptureEnd = "no capture end"
	// ReasonProducerNotStock: the stock build did not write the recorded report.
	ReasonProducerNotStock = "producer not stock"
	// ReasonSubjectNotSame: the recorded and the assessed controller UIDs differ.
	ReasonSubjectNotSame = "subject not the same object"
	// ReasonSubjectUIDNotRecorded: the recorded or the assessed controller UID is unknown.
	ReasonSubjectUIDNotRecorded = "subject UID not recorded"
)

// stockModule is the main module of the stock kgwctl build.
const stockModule = "github.com/DuncanDoyle/kgwctl"

// unusableKey stands in for an unusable recorded comparison key. It never
// parses as a key, so Compare gives the entry no key and no legacy match.
const unusableKey = "kgwctl:compare-unusable"

// Runner runs one offline assessment; offline.Run is the production runner.
type Runner func(ctx context.Context, in offline.Input, o offline.Options) (*offline.Result, error)

// Option tunes New.
type Option func(*options)

type options struct {
	ctx context.Context
	run Runner
	// afterRun is a test seam, called after a successful run.
	afterRun func()
	// input is a test seam that edits the adapter's input before the run.
	input func(*offline.Input)
}

// withInput edits the adapter's input before the run; tests only.
func withInput(f func(*offline.Input)) Option { return func(o *options) { o.input = f } }

// WithContext sets the context of the offline run.
func WithContext(ctx context.Context) Option { return func(o *options) { o.ctx = ctx } }

// WithRunner replaces offline.Run for one analysis; nil keeps offline.Run.
func WithRunner(r Runner) Option { return func(o *options) { o.run = r } }

// Offline is the offline recompute of one bundle (design §15.2): the run's
// result, the selection it covers and, when the recorded report is usable,
// the differences.
type Offline struct {
	// Ran is false when the run produced no result; Error says why.
	Ran   bool
	Error string
	// Result is Snellius's assessment; nil when the run did not run.
	Result *offline.Result
	// Rejections are the bundle adapter's offline.Input.Rejections.
	Rejections []offline.Rejection
	Selection  Selection
	// Compared is true when the recorded report was usable and compared.
	Compared    bool
	Differences []OfflineDifference
}

// Selection is the capture's selected installs and how many results decided
// both evaluated branches (design §15.3). No result install is labelled.
type Selection struct {
	// Installs are the manifest's selected installs, as captured.
	Installs []SelectedInstall `json:"installs"`
	// Reason is why the install detection facts are not usable, once for
	// the whole selection; "" when they are.
	Reason string `json:"reason,omitempty"`
	// Selected counts Installs; Decided the result installs that decided
	// every evaluated branch; Shortfall is Selected less Decided, at least 0.
	Selected  int `json:"selected"`
	Decided   int `json:"decided"`
	Shortfall int `json:"shortfall"`
}

// SelectedInstall is one selected install and its Found ID.
type SelectedInstall struct {
	Namespace  string `json:"namespace"`
	Deployment string `json:"deployment"`
	Chosen     string `json:"chosen,omitempty"`
	// Found is the detection's install ID on a bundle with the
	// install-detection guarantee; "" otherwise.
	Found string `json:"found,omitempty"`
}

// OfflineDifference is a Snellius difference and, for a cleared finding
// kgwctl shows as undecided-offline, why (design §15.2 step 4).
type OfflineDifference struct {
	offline.Difference
	Reason string
}

// newOffline runs the offline chain of design §15.2 on b with the stock
// registry. rec is the recorded report the 4c.3 view decoded.
// A panic anywhere in it is the run gap: the archive is untrusted.
func newOffline(b *kgwbundle.Bundle, rec recordedResult, o options) (out Offline) {
	defer func() {
		if p := recover(); p != nil {
			out = Offline{Error: fmt.Sprintf("offline run panicked: %v", p)}
		}
	}()
	if b.Manifest().End.IsZero() {
		out.Error = ReasonNoCaptureEnd
		return out
	}
	in, r, err := runOffline(b, o)
	out.Rejections = in.Rejections
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Ran, out.Result = true, r
	if o.afterRun != nil {
		o.afterRun()
	}
	out.Selection = selection(b, r)
	if rec.reason == "" {
		out.Compared = true
		out.Differences = clearance(offline.Compare(recordedOf(rec.report), r), rec.report, assessedUID(b))
	}
	return out
}

// runOffline converts b and runs it with no registry, so Snellius uses its
// stock one. newOffline recovers a panic.
func runOffline(b *kgwbundle.Bundle, o options) (in offline.Input, r *offline.Result, err error) {
	if in, err = frombundle.Input(b); err != nil {
		return in, nil, err
	}
	if o.input != nil {
		o.input(&in)
	}
	ctx, run := o.ctx, o.run
	if ctx == nil {
		ctx = context.Background()
	}
	if run == nil {
		run = offline.Run
	}
	if r, err = run(ctx, in, offline.Options{}); err == nil && r == nil {
		err = fmt.Errorf("offline run returned no result")
	}
	return in, r, err
}

// recordedOf flattens the recorded report's findings for offline.Compare.
// An unusable compare gets unusableKey, never the legacy match.
func recordedOf(rep kgwbundle.CheckReport) []offline.Recorded {
	var out []offline.Recorded
	for _, in := range rep.Installs {
		for _, f := range in.Findings {
			r := offline.Recorded{Install: f.Install, ID: f.ID, Code: f.Code, Severity: health.Severity(f.Severity)}
			if f.Resource != nil {
				r.Resource = &objects.Ref{Group: f.Resource.Group, Kind: f.Resource.Kind, Namespace: f.Resource.Namespace, Name: f.Resource.Name}
			}
			switch f.CompareState {
			case kgwbundle.ComparePresent:
				r.Key, r.Reason = f.CompareKey, f.CompareReason
			case kgwbundle.CompareAbsent:
				// No key: Compare takes the legacy match.
			default:
				r.Key = unusableKey
			}
			out = append(out, r)
		}
	}
	return out
}

// selection reads the selected installs and the detection facts of b.
func selection(b *kgwbundle.Bundle, r *offline.Result) Selection {
	_, found, reason := b.InstallDetection()
	return selectionOf(b.Manifest().Scope.Installs, found, b.Guaranteed(kgwbundle.GuaranteeInstallDetection), reason, r)
}

// selectionOf counts the result installs that decided every evaluated branch
// against the selected installs. Found IDs are shown only when guaranteed.
func selectionOf(selected []kgwbundle.Install, found []kgwbundle.FoundInstall, guaranteed bool, reason kgwbundle.Reason, r *offline.Result) Selection {
	// Installs is [] rather than null when nothing is selected.
	s := Selection{Installs: []SelectedInstall{}, Reason: string(reason), Selected: len(selected)}
	for _, in := range selected {
		si := SelectedInstall{Namespace: in.Namespace, Deployment: in.Deployment, Chosen: in.Chosen}
		if guaranteed {
			si.Found = foundID(found, in)
		}
		s.Installs = append(s.Installs, si)
	}
	for _, in := range r.Installs {
		if decidedAll(in) {
			s.Decided++
		}
	}
	s.Shortfall = max(0, s.Selected-s.Decided)
	return s
}

// foundID is the ID of the one found install with in's Deployment; "" when none or several.
func foundID(found []kgwbundle.FoundInstall, in kgwbundle.Install) string {
	id, n := "", 0
	for _, f := range found {
		if f.Namespace == in.Namespace && f.Deployment == in.Deployment {
			id, n = f.ID, n+1
		}
	}
	if n != 1 {
		return ""
	}
	return id
}

// decidedAll reports whether in decided every evaluated branch.
func decidedAll(in offline.InstallResult) bool {
	for _, want := range EvaluatedBranches {
		ok := false
		for _, b := range in.Branches {
			if b.Check == want.Check && b.Branch == want.Branch {
				ok = b.State == BranchDecided
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// clearance keeps a cleared-offline only for a stock producer and the same
// controller object (design §15.2 step 4); any other cleared finding becomes
// undecided-offline with a reason. assessed returns the archived controller
// copy's UID, or "". Every other class stays as Snellius gives it.
func clearance(diffs []offline.Difference, rep kgwbundle.CheckReport, assessed func(namespace, name string) string) []OfflineDifference {
	out := make([]OfflineDifference, 0, len(diffs))
	for _, d := range diffs {
		nd := OfflineDifference{Difference: d}
		if d.Class == offline.ClearedOffline {
			if nd.Reason = clearReason(d.Recorded, rep, assessed); nd.Reason != "" {
				nd.Class = offline.UndecidedOffline
			}
		}
		out = append(out, nd)
	}
	return out
}

// clearReason is why rec may not clear offline; "" when it may.
func clearReason(rec *offline.Recorded, rep kgwbundle.CheckReport, assessed func(namespace, name string) string) string {
	if !stockProducer(rep.Producer) {
		return ReasonProducerNotStock
	}
	var match []kgwbundle.CheckInstall
	for _, in := range rep.Installs {
		if rec != nil && in.ID == rec.Install {
			match = append(match, in)
		}
	}
	if len(match) != 1 || match[0].UID == "" || match[0].UID == kgwbundle.Unknown {
		return ReasonSubjectUIDNotRecorded
	}
	switch got := assessed(match[0].Namespace, match[0].Name); {
	case got == "":
		// No archived copy: the assessed UID is unknown, never a clearance.
		return ReasonSubjectUIDNotRecorded
	case got != match[0].UID:
		return ReasonSubjectNotSame
	}
	return ""
}

// stockProducer reports whether p names the stock build: kgwctl's module and
// the stock registry. The DD-9 hygiene scan allows this Module read only.
func stockProducer(p *kgwbundle.Producer) bool {
	return p != nil && p.Module == stockModule && p.Registry == kgwbundle.RegistryStock
}

// assessedUID returns a reader of the UID of the archived controller copy
// install/<namespace>/<deployment>.yaml, the copy Snellius assessed; "" when
// it is not evidence or has no UID.
func assessedUID(b *kgwbundle.Bundle) func(namespace, name string) string {
	return func(namespace, name string) string {
		f, err := pb.File(name, pb.YAML)
		if err != nil {
			return ""
		}
		var obj struct {
			Metadata struct {
				UID string `yaml:"uid"`
			} `yaml:"metadata"`
		}
		path := pb.Path{pb.InstallDir, namespace, f}.String()
		if _, reason := kgwbundle.DecodeEvidence(b, path, kgwbundle.ContentObject, &obj); reason != "" {
			return ""
		}
		return obj.Metadata.UID
	}
}
