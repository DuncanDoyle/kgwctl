package bundleview

import (
	"encoding/json"
	"fmt"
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
func newRecorded(b *kgwbundle.Bundle) Recorded {
	r, _, _ := decodeRecorded(b)
	return r
}

// decodeRecorded reads the recorded check report and returns why it is not
// evidence. Coverage uses it too, so the two never disagree.
func decodeRecorded(b *kgwbundle.Bundle) (Recorded, kgwbundle.Reason, error) {
	producer, ev, reason := kgwbundle.DecodeCheckProducer(b)
	if reason != "" {
		return unusable(reason, ev.Err)
	}
	var env struct {
		Item json.RawMessage `json:"item"`
	}
	if ev, reason = kgwbundle.DecodeEvidence(b, kgwbundle.CheckPath, kgwbundle.ContentJSON, &env); reason != "" {
		return unusable(reason, ev.Err)
	}
	var item struct {
		GeneratedAt time.Time         `json:"generatedAt"`
		Incomplete  []json.RawMessage `json:"incomplete"`
		Installs    []struct {
			Install struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"install"`
			State    string `json:"state"`
			Counts   Counts `json:"counts"`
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
		return unusable(kgwbundle.ReasonInvalidPayload, fmt.Errorf("%w: %v", kgwbundle.ErrInvalidPayload, err))
	}
	r := Recorded{Usable: true, Producer: producer, GeneratedAt: item.GeneratedAt, Check: env.Item,
		Incomplete: len(item.Incomplete) > 0, incomplete: len(item.Incomplete)}
	for i, in := range item.Installs {
		// A count that the findings list disagrees with counts at its higher value.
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
				return unusable(kgwbundle.ReasonInvalidPayload,
					fmt.Errorf("%w: install %d has a finding of severity %q", kgwbundle.ErrInvalidPayload, i, f.Severity))
			}
		}
		r.Installs = append(r.Installs, ri)
		r.Counts.Error += max(seen.Error, in.Counts.Error)
		r.Counts.Warning += max(seen.Warning, in.Counts.Warning)
		r.Counts.Info += max(seen.Info, in.Counts.Info)
	}
	return r, "", nil
}

func unusable(reason kgwbundle.Reason, err error) (Recorded, kgwbundle.Reason, error) {
	r := Recorded{Reason: string(reason)}
	if err != nil {
		r.Error = err.Error()
	}
	return r, reason, err
}
