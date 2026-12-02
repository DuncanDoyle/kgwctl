package bundleview

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
)

// withCheck is baseManifest with report at the check path.
func withCheck(t *testing.T, report string) *kgwbundle.Bundle {
	t.Helper()
	m := baseManifest()
	m["items"] = []map[string]any{checkItem(len(report))}
	return readArchive(t, m, map[string][]byte{kgwbundle.CheckPath: []byte(report)})
}

func TestRecordedFixtures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		producer bool
	}{
		{"clean", true},
		{"v0.1.1", false},
		// Review Focus 4: a replaced Pod does not make the report unusable.
		{"identity-changed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecorded(readFixture(t, tc.name))
			if !r.Usable || r.Reason != "" || r.Incomplete || r.HasFinding() || len(r.Check) == 0 {
				t.Errorf("recorded = %+v, want a usable report without findings", r)
			}
			if (r.Producer != nil) != tc.producer {
				t.Errorf("producer = %+v, want present %v", r.Producer, tc.producer)
			}
			if r.GeneratedAt.IsZero() {
				t.Error("generatedAt is zero")
			}
		})
	}
}

func TestRecordedFindings(t *testing.T) {
	report := func(installs string) string {
		return `{"kind":"Check","item":{"generatedAt":"2026-01-02T03:04:05Z","installs":[` + installs + `]}}`
	}
	install := func(counts, severities string) string {
		return `{"counts":` + counts + `,"findings":[` + severities + `]}`
	}
	finding := func(sev string) string { return `{"id":"f","severity":"` + sev + `"}` }
	zero := `{"error":0,"warning":0,"info":0}`
	for _, tc := range []struct {
		name    string
		report  string
		counts  Counts
		finding bool
	}{
		{"none", report(install(zero, "")), Counts{}, false},
		{"info only", report(install(`{"error":0,"warning":0,"info":1}`, finding("info"))), Counts{Info: 1}, false},
		{"warning", report(install(`{"error":0,"warning":1,"info":1}`, finding("warning")+","+finding("info"))), Counts{Warning: 1, Info: 1}, true},
		{"error in second install", report(install(zero, "") + "," + install(`{"error":1,"warning":0,"info":0}`, finding("error"))), Counts{Error: 1}, true},
		// The findings decide even when the counts disagree.
		{"counts understate", report(install(zero, finding("warning"))), Counts{Warning: 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecorded(withCheck(t, tc.report))
			if !r.Usable {
				t.Fatalf("unusable: %s %s", r.Reason, r.Error)
			}
			if r.Counts != tc.counts || r.HasFinding() != tc.finding {
				t.Errorf("counts = %+v, finding %v; want %+v, %v", r.Counts, r.HasFinding(), tc.counts, tc.finding)
			}
			if want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC); !r.GeneratedAt.Equal(want) {
				t.Errorf("generatedAt = %v", r.GeneratedAt)
			}
		})
	}
}

// TestRecordedInstalls lists the recorded findings per install for the text
// view, in report order and as written; JSON keeps only the raw item.
func TestRecordedInstalls(t *testing.T) {
	report := `{"kind":"Check","item":{"installs":[{"install":{"id":"ns.kgw","namespace":"ns","name":"kgw"},"state":"degraded",` +
		`"counts":{"error":1,"warning":0,"info":1},"findings":[` +
		`{"id":"a","code":"KGWUI-001","severity":"error","resource":{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","namespace":"default","name":"r"},"message":"m1"},` +
		`{"id":"b","code":"KGWUI-002","severity":"info","message":"m2"}]}]}}`
	r := newRecorded(withCheck(t, report))
	want := []RecordedInstall{{Namespace: "ns", Name: "kgw", State: "degraded", Findings: []RecordedFinding{
		{Severity: "error", Code: "KGWUI-001", Resource: &RecordedRef{Kind: "HTTPRoute", Namespace: "default", Name: "r"}, Message: "m1"},
		{Severity: "info", Code: "KGWUI-002", Message: "m2"},
	}}}
	if !r.Usable || !reflect.DeepEqual(r.Installs, want) {
		t.Fatalf("installs = %+v, want %+v (%s)", r.Installs, want, r.Error)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(`"installs":[{"namespace"`)) || bytes.Contains(out, []byte(`"Installs"`)) {
		t.Errorf("JSON carries the text view's installs: %s", out)
	}
}

func TestRecordedAsWritten(t *testing.T) {
	item := `{"installs":[],"incomplete":[{"name":"logs"}],"producer":{"kgwctl":"v0.2.0","snellius":"v0.9.0"},"extra":1}`
	r := newRecorded(withCheck(t, `{"kind":"Check","item":`+item+`}`))
	if !r.Usable || !r.Incomplete || r.Producer == nil || r.Producer.Kgwctl != "v0.2.0" {
		t.Fatalf("recorded = %+v", r)
	}
	if !bytes.Equal(r.Check, []byte(item)) {
		t.Errorf("check = %s, want the item as written", r.Check)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"usable", "producer", "incomplete", "counts", "check"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("JSON lacks %q: %s", k, out)
		}
	}
}

func TestRecordedUnusable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		b      func(t *testing.T) *kgwbundle.Bundle
		reason kgwbundle.Reason
	}{
		{"not a Check", func(t *testing.T) *kgwbundle.Bundle { return withCheck(t, `{"kind":"Other","item":{"installs":[]}}`) }, kgwbundle.ReasonInvalidPayload},
		{"counts not numbers", func(t *testing.T) *kgwbundle.Bundle {
			return withCheck(t, `{"kind":"Check","item":{"installs":[{"counts":{"error":"x"}}]}}`)
		}, kgwbundle.ReasonInvalidPayload},
		{"unknown severity", func(t *testing.T) *kgwbundle.Bundle {
			return withCheck(t, `{"kind":"Check","item":{"installs":[{"findings":[{"severity":"fatal"}]}]}}`)
		}, kgwbundle.ReasonInvalidPayload},
		{"missing", func(t *testing.T) *kgwbundle.Bundle {
			m := baseManifest()
			m["items"] = []map[string]any{}
			return readArchive(t, m, map[string][]byte{kgwbundle.CheckPath: nil})
		}, kgwbundle.ReasonNoRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.b(t)
			r := newRecorded(b)
			if r.Usable || r.Reason != string(tc.reason) || r.Check != nil || r.HasFinding() {
				t.Errorf("recorded = %+v, want unusable with %q", r, tc.reason)
			}
			// Coverage reads the same verdict, so the two never disagree.
			want := Gap{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(tc.reason)}
			found := false
			for _, g := range newCoverage(b, nil).Gaps {
				found = found || g == want
			}
			if !found {
				t.Errorf("coverage lacks %+v", want)
			}
		})
	}
}
