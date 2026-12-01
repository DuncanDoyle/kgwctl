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

	incomplete int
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
			Counts   Counts `json:"counts"`
			Findings []struct {
				Severity string `json:"severity"`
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
		for _, f := range in.Findings {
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
