package bundleview

import (
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
)

// Recorded is the check report saved at capture (R8, R9): the Check item as
// written, its producer and its own incomplete flag. It is never merged with
// findings this command computes.
type Recorded struct {
	// Usable means the report is evidence; when false, Reason says why and
	// no recorded finding is shown.
	Usable bool   `json:"usable"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// SchemaVersion is the report's own envelope version, as written.
	SchemaVersion string `json:"schemaVersion,omitempty"`
	// Producer names the kgwctl and Snellius versions that wrote the report;
	// absent when the report records none (kgwctl v0.1.x).
	Producer *kgwbundle.Producer `json:"producer,omitempty"`
	// GeneratedAt is the check time; absent when the report has none.
	GeneratedAt time.Time `json:"generatedAt,omitzero"`
	// Incomplete is the report's own flag: some of its inputs were not ok.
	Incomplete bool `json:"incomplete"`
	// Counts are the report's findings per severity, summed over installs.
	Counts Counts `json:"counts"`
	// Check is the saved Check item as written.
	Check json.RawMessage `json:"check,omitempty"`
	// Installs are the report's findings per install, read from Check for the
	// text view; JSON carries Check instead.
	Installs []RecordedInstall `json:"-"`

	incomplete int
}

// RecordedInstall is one install of the recorded report and its findings.
type RecordedInstall struct {
	Namespace string
	Name      string
	State     string
	Findings  []RecordedFinding
}

// RecordedFinding is one recorded finding, as written.
type RecordedFinding struct {
	// Install and ID name the finding as a difference's recorded entry does.
	Install, ID string
	Severity    string
	Code        string
	Resource    *RecordedRef
	Message     string
}

// RecordedRef is the object a recorded finding is about.
type RecordedRef struct {
	Kind      string
	Namespace string
	Name      string
}

// Counts is a number of findings per severity.
type Counts struct {
	Error   int `json:"error"`
	Warning int `json:"warning"`
	Info    int `json:"info"`
}

// HasFinding reports whether the usable report has a finding of severity
// warning or error. Info findings don't count, as in check.
func (r Recorded) HasFinding() bool {
	return r.Usable && (r.Counts.Error > 0 || r.Counts.Warning > 0)
}

// newRecorded reads the recorded check report of b.
func newRecorded(b *kgwbundle.Bundle) Recorded { return decodeRecorded(b).r }

// recordedResult is the recorded report and why it is not evidence.
type recordedResult struct {
	r Recorded
	// report is DecodeCheck's result, which the offline adapter flattens.
	report kgwbundle.CheckReport
	reason kgwbundle.Reason
	err    error
}

// recordedDecodes counts decodeRecorded calls, so a test can pin one per analysis.
var recordedDecodes atomic.Int64

// decodeRecorded reads the recorded check report and why it is not
// evidence. Coverage uses the same result, so the two never disagree.
func decodeRecorded(b *kgwbundle.Bundle) recordedResult {
	recordedDecodes.Add(1)
	// kgwbundle's shared validation: bundle analyze accepts and refuses the same reports as every other reader.
	rep, ev, reason := kgwbundle.DecodeCheck(b)
	if reason != "" {
		return recordedResult{r: unusable(reason, ev.Err), reason: reason, err: ev.Err}
	}
	return recordedResult{r: readRecorded(rep), report: rep}
}

// readRecorded is the view of a report DecodeCheck accepted.
func readRecorded(rep kgwbundle.CheckReport) Recorded {
	r := Recorded{Usable: true, SchemaVersion: rep.SchemaVersion, Producer: rep.Producer, GeneratedAt: rep.GeneratedAt,
		Check: rep.Item, Incomplete: rep.Incomplete > 0, incomplete: rep.Incomplete}
	for _, in := range rep.Installs {
		ri := RecordedInstall{Namespace: in.Namespace, Name: in.Name, State: in.State}
		for _, f := range in.Findings {
			rf := RecordedFinding{Install: f.Install, ID: f.ID, Severity: f.Severity, Code: f.Code, Message: f.Message}
			if f.Resource != nil {
				rf.Resource = &RecordedRef{Kind: f.Resource.Kind, Namespace: f.Resource.Namespace, Name: f.Resource.Name}
			}
			ri.Findings = append(ri.Findings, rf)
		}
		r.Installs = append(r.Installs, ri)
		r.Counts.Error += in.Counts.Error
		r.Counts.Warning += in.Counts.Warning
		r.Counts.Info += in.Counts.Info
	}
	return r
}

func unusable(reason kgwbundle.Reason, err error) Recorded {
	r := Recorded{Reason: string(reason)}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}
