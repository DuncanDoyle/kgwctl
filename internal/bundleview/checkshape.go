package bundleview

import (
	"encoding/json"
	"time"
)

// checkShape mirrors the JSON of kgwctl's Check report (internal/view), so a
// known field of the wrong type fails the decode (R21). Unknown fields are
// ignored, so additive fields of a newer writer stay usable. A test pins it
// to view.Check without importing the cluster packages here.
type checkShape struct {
	Context     string            `json:"context"`
	GeneratedAt time.Time         `json:"generatedAt"`
	Installs    []installShape    `json:"installs"`
	Incomplete  []inputShape      `json:"incomplete,omitempty"`
	Observation *observationShape `json:"observation,omitempty"`
	Producer    *producerShape    `json:"producer,omitempty"`
}

type producerShape struct {
	Kgwctl   string `json:"kgwctl"`
	Snellius string `json:"snellius"`
}

type inputShape struct {
	Resource string `json:"input"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
}

type installShape struct {
	Install struct {
		ID        string `json:"id"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Version   string `json:"version,omitempty"`
	} `json:"install"`
	State string `json:"state"`
	// Counts is a pointer so that a report without counts is told apart.
	Counts   *Counts        `json:"counts"`
	Findings []findingShape `json:"findings"`
	Groups   []struct {
		ID       string    `json:"id"`
		Cause    *refShape `json:"cause,omitempty"`
		Findings []string  `json:"findings"`
	} `json:"groups"`
	Checks []struct {
		Name        string `json:"name"`
		OK          bool   `json:"ok"`
		Pending     bool   `json:"pending"`
		Unavailable string `json:"unavailable"`
		Error       string `json:"error,omitempty"`
		Detail      string `json:"detail,omitempty"`
		Hold        *struct {
			Until  time.Time `json:"until"`
			Count  int       `json:"count"`
			Reason string    `json:"reason"`
		} `json:"hold,omitempty"`
	} `json:"checks"`
}

type refShape struct {
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

type nextStepShape struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	Note        string `json:"note,omitempty"`
}

type fixShape struct {
	Title  string   `json:"title"`
	Target refShape `json:"target"`
	Create bool     `json:"create,omitempty"`
	Path   string   `json:"path,omitempty"`
	YAML   string   `json:"yaml"`
	Basis  string   `json:"basis"`
}

type findingShape struct {
	ID        string          `json:"id"`
	Code      string          `json:"code"`
	Slug      string          `json:"slug"`
	Severity  string          `json:"severity"`
	Resource  *refShape       `json:"resource,omitempty"`
	Message   string          `json:"message"`
	Detail    string          `json:"detail,omitempty"`
	Since     *time.Time      `json:"since,omitempty"`
	Group     string          `json:"group,omitempty"`
	Evidence  json.RawMessage `json:"evidence,omitempty"`
	NextSteps []nextStepShape `json:"nextSteps,omitempty"`
	Fix       *fixShape       `json:"fix,omitempty"`
}

type observationShape struct {
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt"`
	StopReason string    `json:"stopReason"`
	Observed   []struct {
		ID         string     `json:"id"`
		Install    string     `json:"install"`
		Code       string     `json:"code"`
		Severity   string     `json:"severity"`
		Resource   *refShape  `json:"resource,omitempty"`
		Message    string     `json:"message"`
		Detail     string     `json:"detail,omitempty"`
		FirstSeen  time.Time  `json:"firstSeen"`
		ClearedAt  *time.Time `json:"clearedAt,omitempty"`
		LostAt     *time.Time `json:"lostAt,omitempty"`
		Severities []struct {
			Severity string    `json:"severity"`
			At       time.Time `json:"at"`
		} `json:"severities"`
		Evidence  json.RawMessage `json:"evidence,omitempty"`
		NextSteps []nextStepShape `json:"nextSteps,omitempty"`
		Fix       *fixShape       `json:"fix,omitempty"`
	} `json:"observed"`
}
