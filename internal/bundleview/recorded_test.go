package bundleview

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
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

// checkEnv is a Check envelope of the current schema around item.
func checkEnv(item string) string {
	return `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Check","item":` + item + `}`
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
			if r.GeneratedAt.IsZero() || r.SchemaVersion != "kgwctl.kgateway.dev/v1alpha2" {
				t.Errorf("generatedAt %v, schemaVersion %q", r.GeneratedAt, r.SchemaVersion)
			}
		})
	}
}

// report is a Check envelope with installs, generated at a fixed time.
func report(installs string) string {
	return checkEnv(`{"generatedAt":"2026-01-02T03:04:05Z","installs":[` + installs + `]}`)
}

func install(counts, findings string) string {
	return `{"counts":` + counts + `,"findings":[` + findings + `]}`
}

func finding(sev string) string { return `{"id":"f","severity":"` + sev + `"}` }

const zeroCounts = `{"error":0,"warning":0,"info":0}`

func TestRecordedFindings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		report  string
		counts  Counts
		finding bool
	}{
		{"none", report(install(zeroCounts, "")), Counts{}, false},
		{"info only", report(install(`{"error":0,"warning":0,"info":1}`, finding("info"))), Counts{Info: 1}, false},
		{"warning", report(install(`{"error":0,"warning":1,"info":1}`, finding("warning")+","+finding("info"))), Counts{Warning: 1, Info: 1}, true},
		{"error in second install", report(install(zeroCounts, "") + "," + install(`{"error":1,"warning":0,"info":0}`, finding("error"))), Counts{Error: 1}, true},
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
	rep := checkEnv(`{"installs":[{"install":{"id":"ns.kgw","namespace":"ns","name":"kgw"},"state":"degraded",` +
		`"counts":{"error":1,"warning":0,"info":1},"findings":[` +
		`{"id":"a","code":"KGWUI-001","severity":"error","resource":{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","namespace":"default","name":"r"},"message":"m1"},` +
		`{"id":"b","code":"KGWUI-002","severity":"info","message":"m2"}]}]}`)
	r := newRecorded(withCheck(t, rep))
	want := []RecordedInstall{{Namespace: "ns", Name: "kgw", State: "degraded", Findings: []RecordedFinding{
		{Install: "ns.kgw", ID: "a", Severity: "error", Code: "KGWUI-001", Resource: &RecordedRef{Kind: "HTTPRoute", Namespace: "default", Name: "r"}, Message: "m1"},
		{Install: "ns.kgw", ID: "b", Severity: "info", Code: "KGWUI-002", Message: "m2"},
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

// TestRecordedNullable accepts null only where kgwctl writes a pointer, and
// any object as evidence.
func TestRecordedNullable(t *testing.T) {
	one := `{"error":1,"warning":0,"info":0}`
	for _, rep := range []string{
		report(install(one, `{"id":"f","severity":"error","resource":null,"since":null,"fix":null}`)),
		report(install(one, `{"id":"f","severity":"error","evidence":{"kind":"x","nested":[1,{"a":null}]}}`)),
		report(`{"counts":` + zeroCounts + `,"findings":[],"checks":[{"name":"x","ok":true,"hold":null}],"groups":[{"id":"g","cause":null,"findings":[]}]}`),
		checkEnv(`{"installs":[],"observation":null,"producer":null}`),
		// N3: distinct unknown fields that differ only in case are additive, and kept.
		checkEnv(`{"installs":[],"extra":1,"Extra":2,"EXTRA":{"x":null}}`),
		report(install(one, `{"id":"f","severity":"error","future":1,"Future":"x"}`)),
	} {
		if r := newRecorded(withCheck(t, rep)); !r.Usable {
			t.Errorf("%s: unusable: %s", rep, r.Error)
		}
	}
}

// TestRecordedAsWritten keeps the item byte for byte, unknown additive
// fields included, and the capture-time schema version.
func TestRecordedAsWritten(t *testing.T) {
	item := `{"installs":[{"counts":` + zeroCounts + `,"findings":[],"future":{"x":1}}],"incomplete":[{"input":"logs","state":"denied"}],` +
		`"producer":{"kgwctl":"v0.2.0","snellius":"v0.9.0"},"extra":1}`
	r := newRecorded(withCheck(t, checkEnv(item)))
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
	for _, k := range []string{"usable", "schemaVersion", "producer", "incomplete", "counts", "check"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("JSON lacks %q: %s", k, out)
		}
	}
	if string(fields["schemaVersion"]) != `"kgwctl.kgateway.dev/v1alpha2"` {
		t.Errorf("schemaVersion = %s", fields["schemaVersion"])
	}
}

func TestRecordedUnusable(t *testing.T) {
	inst := func(fields string) string {
		return report(`{"counts":` + zeroCounts + `,"findings":[],` + fields + `}`)
	}
	item := func(fields string) string { return checkEnv(`{"installs":[],` + fields + `}`) }
	// checkUnusable checks r and that coverage reads the same verdict.
	checkUnusable := func(t *testing.T, b *kgwbundle.Bundle, reason kgwbundle.Reason, errText string) {
		t.Helper()
		r := newRecorded(b)
		if r.Usable || r.Reason != string(reason) || r.Check != nil || r.HasFinding() || !strings.Contains(r.Error, errText) {
			t.Errorf("recorded = %+v, want unusable with %q and %q", r, reason, errText)
		}
		want := Gap{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(reason)}
		found := false
		for _, g := range newCoverage(b, nil).Gaps {
			found = found || g == want
		}
		if !found {
			t.Errorf("coverage lacks %+v", want)
		}
	}
	t.Run("not a Check", func(t *testing.T) {
		b := withCheck(t, `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Other","item":{"installs":[]}}`)
		checkUnusable(t, b, kgwbundle.ReasonInvalidPayload, "")
	})
	t.Run("missing", func(t *testing.T) {
		m := baseManifest()
		m["items"] = []map[string]any{}
		checkUnusable(t, readArchive(t, m, map[string][]byte{kgwbundle.CheckPath: nil}), kgwbundle.ReasonNoRecord, "")
	})

	// R21 and the count rule: each makes the report unusable, never a finding or clean.
	for _, tc := range []struct{ name, report, err string }{
		{"unknown severity", report(install(zeroCounts, finding("fatal"))), `severity "fatal"`},
		{"empty severity", report(install(zeroCounts, finding(""))), `severity ""`},
		{"counts not numbers", report(`{"counts":{"error":"x"},"findings":[]}`), "counts"},
		{"stored warning without an entry", report(install(`{"error":0,"warning":1,"info":0}`, "")), "counts"},
		{"entry beyond the stored counts", report(install(zeroCounts, finding("warning"))), "counts"},
		{"info count off", report(install(`{"error":0,"warning":0,"info":2}`, finding("info"))), "counts"},
		{"counts missing", report(`{"findings":[` + finding("error") + `]}`), "counts"},
		{"checks not a list", inst(`"checks":7`), "checks"},
		{"check ok not a bool", inst(`"checks":[{"name":"x","ok":"yes"}]`), "ok"},
		{"hold until not a time", inst(`"checks":[{"name":"x","hold":{"until":"soon"}}]`), `parsing time "soon"`},
		{"groups not a list", inst(`"groups":{}`), "groups"},
		{"group cause not an object", inst(`"groups":[{"id":"g","cause":"x"}]`), "cause"},
		{"state not a string", inst(`"state":1`), "state"},
		{"install ref not an object", inst(`"install":"x"`), "install"},
		{"finding detail not a string", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","detail":3}`)), "detail"},
		{"finding since not a time", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","since":"x"}`)), `parsing time "x"`},
		{"next step not an object", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","nextSteps":[1]}`)), "nextSteps"},
		{"fix target not an object", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","fix":{"target":1}}`)), "target"},
		{"context not a string", item(`"context":5`), "context"},
		{"generatedAt not a time", item(`"generatedAt":"yesterday"`), `parsing time "yesterday"`},
		{"incomplete entry not an object", item(`"incomplete":[7]`), "incomplete"},
		{"observation not an object", item(`"observation":[]`), "observation"},
		{"observed severities not a list", item(`"observation":{"observed":[{"severities":1}]}`), "severities"},
		// null is the wrong type for a list, a boolean, a string or a required object.
		{"checks null", inst(`"checks":null`), "checks"},
		{"check ok null", inst(`"checks":[{"name":"x","ok":null}]`), "ok"},
		{"check entry null", inst(`"checks":[null]`), "checks[0]"},
		{"findings null", report(`{"counts":` + zeroCounts + `,"findings":null}`), "findings"},
		{"groups null", inst(`"groups":null`), "groups"},
		{"install ref null", inst(`"install":null`), "install"},
		{"counts null", report(`{"counts":null,"findings":[]}`), "counts"},
		{"state null", inst(`"state":null`), "state"},
		{"installs entry null", report(`null`), "installs[0]"},
		{"incomplete null", item(`"incomplete":null`), "incomplete"},
		{"observed null", item(`"observation":{"observed":null}`), "observed"},
		{"next steps null", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","nextSteps":null}`)), "nextSteps"},
		// Evidence is an object, whatever its content.
		{"evidence a string", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","evidence":"x"}`)), "evidence"},
		{"evidence a list", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","evidence":[]}`)), "evidence"},
		{"evidence null", report(install(`{"error":1,"warning":0,"info":0}`, `{"id":"f","severity":"error","evidence":null}`)), "evidence"},
		{"observed evidence a number", item(`"observation":{"observed":[{"evidence":1}]}`), "evidence"},
		// encoding/json lets the last of two case variants win, which could hide a finding.
		{"findings repeated in another case", report(`{"counts":{"error":0,"warning":1,"info":0},"findings":[` + finding("warning") +
			`],"Findings":[],"COUNTS":` + zeroCounts + `}`), "repeats"},
		// An exact repeat, known or not, makes the saved item ambiguous: JSON keeps both, YAML one.
		{"unknown field repeated in the item", item(`"extra":1,"extra":2`), `"extra" repeats`},
		{"unknown field repeated in a finding", report(install(`{"error":1,"warning":0,"info":0}`,
			`{"id":"f","severity":"error","future":1,"future":2}`)), `"future" repeats`},
		{"unknown field repeated in an install", inst(`"x":1,"x":1`), `"x" repeats`},
		{"known field repeated exactly", inst(`"state":"a","state":"b"`), `"state" repeats`},
		{"unknown schema version", strings.Replace(report(""), "v1alpha2", "v9", 1), "schema version"},
		{"no schema version", `{"kind":"Check","item":{"installs":[]}}`, "schema version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkUnusable(t, withCheck(t, tc.report), kgwbundle.ReasonInvalidPayload, tc.err)
		})
	}
}
