package bundleview

import (
	"encoding/json"
	"fmt"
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
	Severity string
	Code     string
	Resource *RecordedRef
	Message  string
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

// Finding severities of a Check report.
const (
	severityError   = "error"
	severityWarning = "warning"
	severityInfo    = "info"
)

// newRecorded reads the recorded check report of b.
func newRecorded(b *kgwbundle.Bundle) Recorded { return decodeRecorded(b).r }

// recordedResult is the recorded report and why it is not evidence.
type recordedResult struct {
	r      Recorded
	reason kgwbundle.Reason
	err    error
}

// recordedDecodes counts decodeRecorded calls, so a test can pin one per analysis.
var recordedDecodes atomic.Int64

// decodeRecorded reads the recorded check report and why it is not
// evidence. Coverage uses the same result, so the two never disagree.
func decodeRecorded(b *kgwbundle.Bundle) recordedResult {
	recordedDecodes.Add(1)
	r, reason, err := readRecorded(b)
	return recordedResult{r, reason, err}
}

func readRecorded(b *kgwbundle.Bundle) (Recorded, kgwbundle.Reason, error) {
	producer, ev, reason := kgwbundle.DecodeCheckProducer(b)
	if reason != "" {
		return unusable(reason, ev.Err)
	}
	var env struct {
		SchemaVersion string          `json:"schemaVersion"`
		Item          json.RawMessage `json:"item"`
	}
	if ev, reason = kgwbundle.DecodeEvidence(b, kgwbundle.CheckPath, kgwbundle.ContentJSON, &env); reason != "" {
		return unusable(reason, ev.Err)
	}
	invalid := func(format string, args ...any) (Recorded, kgwbundle.Reason, error) {
		return unusable(kgwbundle.ReasonInvalidPayload, fmt.Errorf("%w: "+format, append([]any{kgwbundle.ErrInvalidPayload}, args...)...))
	}
	if !knownCheckSchemas[env.SchemaVersion] {
		return invalid("unknown schema version %q", env.SchemaVersion)
	}
	if err := validateShape(env.Item, checkShape); err != nil {
		return invalid("%v", err)
	}
	// Only what the view shows is decoded; the rest, observation included, stays raw in Check.
	var item struct {
		GeneratedAt time.Time  `json:"generatedAt"`
		Incomplete  []struct{} `json:"incomplete"`
		Installs    []struct {
			Install struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"install"`
			State    string  `json:"state"`
			Counts   *Counts `json:"counts"`
			Findings []struct {
				Severity string `json:"severity"`
				Code     string `json:"code"`
				Resource *struct {
					Kind      string `json:"kind"`
					Namespace string `json:"namespace"`
					Name      string `json:"name"`
				} `json:"resource"`
				Message string `json:"message"`
			} `json:"findings"`
		} `json:"installs"`
	}
	if err := json.Unmarshal(env.Item, &item); err != nil {
		return invalid("%v", err)
	}
	r := Recorded{Usable: true, SchemaVersion: env.SchemaVersion, Producer: producer, GeneratedAt: item.GeneratedAt,
		Check: env.Item, Incomplete: len(item.Incomplete) > 0, incomplete: len(item.Incomplete)}
	for i, in := range item.Installs {
		// The entries decide; stored counts must match them exactly.
		var seen Counts
		ri := RecordedInstall{Namespace: in.Install.Namespace, Name: in.Install.Name, State: in.State}
		for _, f := range in.Findings {
			rf := RecordedFinding{Severity: f.Severity, Code: f.Code, Message: f.Message}
			if f.Resource != nil {
				rf.Resource = &RecordedRef{Kind: f.Resource.Kind, Namespace: f.Resource.Namespace, Name: f.Resource.Name}
			}
			ri.Findings = append(ri.Findings, rf)
			switch f.Severity {
			case severityError:
				seen.Error++
			case severityWarning:
				seen.Warning++
			case severityInfo:
				seen.Info++
			default:
				return invalid("install %d has a finding of severity %q", i, f.Severity)
			}
		}
		if in.Counts == nil || *in.Counts != seen {
			return invalid("install %d: counts %+v do not match its findings %+v", i, in.Counts, seen)
		}
		r.Installs = append(r.Installs, ri)
		// Sums of entry counts, which the report's size bounds.
		r.Counts.Error += seen.Error
		r.Counts.Warning += seen.Warning
		r.Counts.Info += seen.Info
	}
	return r, "", nil
}

// knownCheckSchemas are the Check envelope versions this reader interprets;
// v1alpha1 and v1alpha2 share the Check shape.
var knownCheckSchemas = map[string]bool{
	"kgwctl.kgateway.dev/v1alpha1": true,
	"kgwctl.kgateway.dev/v1alpha2": true,
}

func unusable(reason kgwbundle.Reason, err error) (Recorded, kgwbundle.Reason, error) {
	r := Recorded{Reason: string(reason)}
	if err != nil {
		r.Error = err.Error()
	}
	return r, reason, err
}
