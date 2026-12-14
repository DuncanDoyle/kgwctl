package bundleview

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/health"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/offline"

	"github.com/DuncanDoyle/kgwctl/internal/view"
)

// Subjects of an offline gap (design §15.6).
const (
	// GapSubjectRun: the offline run produced no result.
	GapSubjectRun = "run"
	// GapSubjectSelection: fewer result installs decided every evaluated
	// branch than the capture selected.
	GapSubjectSelection = "selection"
	// GapSubjectAdapterRejections: the bundle adapter rejected members.
	GapSubjectAdapterRejections = "adapter-rejections"
)

// Reasons of an offline gap that this package writes.
const (
	// reasonShortfall: a selection shortfall with no could-not-check reason to show.
	reasonShortfall = "fewer decided results than selected installs"
	reasonRejected  = "rejected"
)

// Compare states of a recorded entry in a difference.
const (
	compareStatePresent  = "present"
	compareStateAbsent   = "absent"
	compareStateUnusable = "unusable"
)

// Recomputed is the offline recompute as the envelope shows it (design
// §15.5). It never merges with the recorded findings.
type Recomputed struct {
	// Ran is false when the run produced no result; Error says why.
	Ran   bool   `json:"ran"`
	Error string `json:"error,omitempty"`
	// Snellius is the version that computed the result.
	Snellius string `json:"snellius,omitempty"`
	// Now is the capture end, the run's clock.
	Now         time.Time `json:"now,omitzero"`
	Convergence string    `json:"convergence,omitempty"`
	// Evaluated are the branches whose outcome decides coverage (§15.4).
	Evaluated []Branch            `json:"evaluated"`
	Installs  []RecomputedInstall `json:"installs"`
	// Selection is absent when the run did not run.
	Selection *Selection `json:"selection,omitempty"`
	// Coverage are Snellius's notes, run-generated ones included; shown, not gaps.
	Coverage []CoverageNote `json:"coverage"`
	// AdapterRejections are the bundle adapter's rejections; any is a gap.
	AdapterRejections []AdapterRejection `json:"adapterRejections"`
	// Compared is true when the recorded report was usable and compared.
	Compared bool `json:"compared"`
}

// RecomputedInstall is one install of the offline result.
type RecomputedInstall struct {
	Install string `json:"install"`
	// State is never healthy offline.
	State    string              `json:"state"`
	Findings []RecomputedFinding `json:"findings"`
	Branches []BranchOutcome     `json:"branches"`
}

// RecomputedFinding is one finding the offline run decided. It has no next
// steps: check's steps are commands against a cluster.
type RecomputedFinding struct {
	ID       string       `json:"id"`
	Code     string       `json:"code"`
	Slug     string       `json:"slug"`
	Severity string       `json:"severity"`
	Install  string       `json:"install"`
	Resource *objects.Ref `json:"resource,omitempty"`
	Message  string       `json:"message"`
	Detail   string       `json:"detail,omitempty"`
	// Evidence is the typed facts through check's JSON projection.
	Evidence json.RawMessage `json:"evidence,omitempty"`
	Compare  *view.Compare   `json:"compare,omitempty"`
}

// BranchOutcome is whether one branch of one check decided offline.
type BranchOutcome struct {
	Check  string   `json:"check"`
	Branch string   `json:"branch"`
	Codes  []string `json:"codes"`
	// State is BranchDecided or BranchCouldNotCheck.
	State string `json:"state"`
	// Reason is Snellius's text for people, not a contract.
	Reason string `json:"reason,omitempty"`
}

// CoverageNote is one of Snellius's notes on the input it could not use.
type CoverageNote struct {
	Input  string `json:"input"`
	Reason string `json:"reason"`
}

// AdapterRejection is one member the bundle adapter rejected.
type AdapterRejection struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// Difference is one recorded or recomputed finding that is not the same in
// both (design §15.5).
type Difference struct {
	// Class is changed, cleared-offline, undecided-offline or new-offline.
	Class string `json:"class"`
	// Reason says why kgwctl shows a cleared finding as undecided-offline.
	Reason     string             `json:"reason,omitempty"`
	Key        string             `json:"key,omitempty"`
	Recorded   *DifferenceEntry   `json:"recorded,omitempty"`
	Recomputed *RecomputedFinding `json:"recomputed,omitempty"`
}

// DifferenceEntry is the recorded side of a difference.
type DifferenceEntry struct {
	Install  string       `json:"install"`
	ID       string       `json:"id"`
	Code     string       `json:"code"`
	Severity string       `json:"severity"`
	Resource *objects.Ref `json:"resource,omitempty"`
	// CompareState is present, absent or unusable.
	CompareState string `json:"compareState"`
}

// HasFinding reports whether any result install has a recomputed finding of
// severity warning or error (design §15.6 row 2).
func (r Recomputed) HasFinding() bool { return r.FindingCount() > 0 }

// FindingCount counts the recomputed findings of severity warning or error.
func (r Recomputed) FindingCount() int {
	n := 0
	for _, in := range r.Installs {
		for _, f := range in.Findings {
			if f.Severity == string(health.SeverityError) || f.Severity == string(health.SeverityWarning) {
				n++
			}
		}
	}
	return n
}

// recomputedOf is the envelope view of o.
func recomputedOf(o Offline) Recomputed {
	r := Recomputed{Ran: o.Ran, Error: o.Error, Evaluated: slices.Clone(EvaluatedBranches), Installs: []RecomputedInstall{},
		Coverage: []CoverageNote{}, AdapterRejections: []AdapterRejection{}, Compared: o.Compared}
	for _, rj := range o.Rejections {
		r.AdapterRejections = append(r.AdapterRejections, AdapterRejection{Source: rj.Source, Reason: rj.Reason})
	}
	res := o.Result
	if !o.Ran || res == nil {
		return r
	}
	r.Snellius, r.Now, r.Convergence = res.Snellius, res.CapturedAt, res.Convergence
	sel := o.Selection
	r.Selection = &sel
	for _, n := range res.Coverage {
		r.Coverage = append(r.Coverage, CoverageNote{Input: n.Input, Reason: n.Reason})
	}
	for _, in := range res.Installs {
		ri := RecomputedInstall{Install: in.Install, State: string(in.State), Findings: []RecomputedFinding{}, Branches: []BranchOutcome{}}
		for i := range in.Findings {
			ri.Findings = append(ri.Findings, recomputedFinding(&in.Findings[i]))
		}
		for _, b := range in.Branches {
			ri.Branches = append(ri.Branches, BranchOutcome{Check: b.Check, Branch: b.Branch, Codes: slices.Clone(b.Codes), State: b.State, Reason: b.Reason})
		}
		r.Installs = append(r.Installs, ri)
	}
	return r
}

// recomputedFinding maps f; its evidence goes through check's projection.
func recomputedFinding(f *health.Finding) RecomputedFinding {
	rf := RecomputedFinding{ID: f.ID, Code: f.Code, Slug: f.Slug, Severity: string(f.Severity), Install: f.Install,
		Resource: f.Resource, Message: view.Redact(f.Message), Detail: view.Redact(f.Detail), Evidence: view.Evidence(f.Facts, view.Redactor{})}
	if f.Compare != nil {
		rf.Compare = &view.Compare{Key: f.Compare.Key, Reason: f.Compare.Reason}
	}
	return rf
}

// differencesOf is the envelope view of o's differences: nil when the
// comparison did not run, so the field is omitted, else a list.
func differencesOf(o Offline) []Difference {
	if !o.Compared {
		return nil
	}
	out := []Difference{}
	for _, d := range o.Differences {
		out = append(out, differenceOf(d))
	}
	return out
}

// differenceOf maps d. The recorded compare state is read back from the key
// recordedOf gave it.
func differenceOf(d OfflineDifference) Difference {
	out := Difference{Class: string(d.Class), Reason: d.Reason, Key: d.Key}
	if rec := d.Recorded; rec != nil {
		state := compareStatePresent
		switch rec.Key {
		case "":
			state = compareStateAbsent
		case unusableKey:
			state = compareStateUnusable
		}
		out.Recorded = &DifferenceEntry{Install: rec.Install, ID: rec.ID, Code: rec.Code, Severity: string(rec.Severity),
			Resource: rec.Resource, CompareState: state}
	}
	if d.Recomputed != nil {
		f := recomputedFinding(d.Recomputed)
		out.Recomputed = &f
	}
	return out
}

// offlineGaps are the offline gaps of design §15.6: the run, a selection
// shortfall and adapter rejections.
func offlineGaps(o Offline) []Gap {
	var gaps []Gap
	if !o.Ran {
		gaps = append(gaps, Gap{Kind: GapOffline, Subject: GapSubjectRun, Reason: o.Error})
	} else if n := o.Selection.Shortfall; n > 0 {
		gaps = append(gaps, Gap{Kind: GapOffline, Subject: GapSubjectSelection, Reason: shortfallReason(o.Result), Count: n})
	}
	if n := len(o.Rejections); n > 0 {
		gaps = append(gaps, Gap{Kind: GapOffline, Subject: GapSubjectAdapterRejections, Reason: reasonRejected, Count: n})
	}
	return gaps
}

// shortfallReason joins the distinct could-not-check reasons Snellius gave
// on the evaluated branches, so the cause of a shortfall is visible.
// Selection is a count, so a competitor's reasons can be among them.
func shortfallReason(r *offline.Result) string {
	var reasons []string
	if r != nil {
		for _, in := range r.Installs {
			for _, b := range in.Branches {
				if b.State != BranchDecided && b.Reason != "" && slices.Contains(EvaluatedBranches, Branch{Check: b.Check, Branch: b.Branch}) &&
					!slices.Contains(reasons, b.Reason) {
					reasons = append(reasons, b.Reason)
				}
			}
		}
	}
	if len(reasons) == 0 {
		return reasonShortfall
	}
	return strings.Join(reasons, "; ")
}
