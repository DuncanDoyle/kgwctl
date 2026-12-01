package bundleview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
)

// listenerSummary is bundle.listeners of a conformance fixture summary: the
// facts a parser must report and what ListenerEvidence decides.
type listenerSummary struct {
	Used     int    `json:"used"`
	Last     int    `json:"last"`
	Decoded  bool   `json:"decoded"`
	Skipped  int    `json:"skipped"`
	Eligible bool   `json:"eligible"`
	Complete bool   `json:"complete"`
	Reason   string `json:"reason"`
}

func readSummary(t *testing.T, name string) *listenerSummary {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir(t), name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Bundle struct {
			Listeners *listenerSummary `json:"listeners"`
		} `json:"bundle"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s.Bundle.Listeners
}

// onlyProxy returns the single proxy of b.
func onlyProxy(t *testing.T, b *kgwbundle.Bundle) (Proxy, []Gap) {
	t.Helper()
	ps, gaps := newProxies(b)
	if len(ps) != 1 {
		t.Fatalf("proxies = %+v, want one", ps)
	}
	return ps[0], gaps
}

// TestProxiesListenerFacts checks the facts fed from xdsview against each
// fixture summary, and that the replica gap follows the verdict.
func TestProxiesListenerFacts(t *testing.T) {
	for _, name := range []string{
		"clean", "v0.1.1", "no-endpoints", "dump-with-redactions", "dump-without-route-section",
		"rejected-listener", "listener-error-state", "listener-section-empty", "listener-section-missing",
		"listener-section-undecodable", "listener-null-entries", "listener-malformed-and-error-state",
		"listener-earlier-section-malformed", "listener-last-section-fails",
	} {
		t.Run(name, func(t *testing.T) {
			want := readSummary(t, name)
			if want == nil {
				t.Fatal("summary has no listener facts")
			}
			if name == "listener-last-section-fails" {
				// kgwbundle v0.2.0's summary assumes a fallback; xdsview reports the
				// last section undecoded. Goes with the next kgwbundle patch.
				want = &listenerSummary{Used: -1, Last: 1, Reason: string(kgwbundle.ReasonListenersUndecodable)}
			}
			p, gaps := onlyProxy(t, readFixture(t, name))
			got := p.Sections
			if !p.Usable || got == nil || got.Skipped == nil {
				t.Fatalf("proxy = %+v, want a usable dump with sections and a skipped count", p)
			}
			gotSummary := listenerSummary{Used: got.Used, Last: got.Last, Decoded: got.Decoded, Skipped: *got.Skipped,
				Eligible: got.Eligible, Complete: got.Complete, Reason: p.Reason}
			if gotSummary != *want {
				t.Errorf("facts:\n got %+v\nwant %+v", gotSummary, *want)
			}
			var wantGaps []Gap
			if !want.Complete {
				wantGaps = []Gap{{Kind: GapReplica, Subject: "kgateway-system/http-a", Reason: want.Reason}}
			}
			if !slices.Equal(gaps, wantGaps) {
				t.Errorf("gaps = %+v, want %+v", gaps, wantGaps)
			}
			if !want.Eligible && len(p.Listeners) != 0 {
				t.Errorf("listeners of an ineligible section: %+v", p.Listeners)
			}
			if p.Routes != Unknown || p.Convergence != Unknown {
				t.Errorf("routes %q, convergence %q, want unknown", p.Routes, p.Convergence)
			}
		})
	}
}

func TestProxiesListeners(t *testing.T) {
	p, _ := onlyProxy(t, readFixture(t, "clean"))
	if len(p.Listeners) != 1 || p.Listeners[0].ID != "L0" || p.Listeners[0].Status != "active" || p.Listeners[0].Name == "" || p.HasListenerError() {
		t.Errorf("clean listeners = %+v", p.Listeners)
	}
	if p.Namespace != "kgateway-system" || p.Pod != "http-a" || p.UID == "" || p.Owner != "kgateway-system/http" {
		t.Errorf("identity = %+v", p)
	}

	p, _ = onlyProxy(t, readFixture(t, "rejected-listener"))
	if len(p.Listeners) != 1 || p.Listeners[0].Status != "rejected" || p.Listeners[0].Error == nil || !p.HasListenerError() {
		t.Errorf("rejected listeners = %+v", p.Listeners)
	}

	// An active listener that kept serving after a rejected update.
	p, _ = onlyProxy(t, readFixture(t, "listener-error-state"))
	l := p.Listeners
	if len(l) != 1 || l[0].Status != "active" || l[0].Error == nil || !strings.Contains(l[0].Error.Details, "duplicate") ||
		l[0].Error.LastAttempt == "" || !p.HasListenerError() {
		t.Errorf("error-state listeners = %+v", l)
	}

	// A skipped entry leaves a hole; the error next to it is still a finding.
	p, gaps := onlyProxy(t, readFixture(t, "listener-malformed-and-error-state"))
	if len(p.Listeners) != 1 || p.Listeners[0].ID != "L1" || !p.HasListenerError() || len(gaps) != 1 {
		t.Errorf("malformed-and-error-state = %+v, gaps %+v", p.Listeners, gaps)
	}
}

func TestProxiesUnusable(t *testing.T) {
	for _, tc := range []struct {
		name, reason, err string
	}{
		{"identity-changed", string(kgwbundle.ReasonIdentityNotVerified), ""},
		{"dump-too-deep", string(kgwbundle.ReasonUndecodable), "nesting too deep"},
		{"dropped-oversize-dump", string(kgwbundle.ReasonNotCommitted), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, gaps := onlyProxy(t, readFixture(t, tc.name))
			if p.Usable || p.Reason != tc.reason || !strings.Contains(p.Error, tc.err) || p.Sections != nil || len(p.Listeners) != 0 {
				t.Errorf("proxy = %+v, want unusable with %q", p, tc.reason)
			}
			want := []Gap{{Kind: GapReplica, Subject: p.Namespace + "/" + p.Pod, Reason: tc.reason}}
			if !slices.Equal(gaps, want) {
				t.Errorf("gaps = %+v, want %+v", gaps, want)
			}
			if p.Endpoints != Unknown {
				t.Errorf("endpoints = %q, want unknown", p.Endpoints)
			}
		})
	}
}

func TestProxiesEndpoints(t *testing.T) {
	if p, _ := onlyProxy(t, readFixture(t, "clean")); p.Endpoints != EndpointsCaptured {
		t.Errorf("clean endpoints = %q", p.Endpoints)
	}
	if p, _ := onlyProxy(t, readFixture(t, "no-endpoints")); p.Endpoints != Unknown {
		t.Errorf("no-endpoints endpoints = %q", p.Endpoints)
	}
}

func TestProxiesNone(t *testing.T) {
	ps, gaps := newProxies(readFixture(t, "proxy-list-empty"))
	if ps == nil || len(ps) != 0 || len(gaps) != 0 {
		t.Errorf("proxies = %+v, gaps %+v; want an empty list and no gap", ps, gaps)
	}
}

// dumpArchive is a whole bundle with one proxy replica whose dump is dump.
func dumpArchive(t *testing.T, dump string) *kgwbundle.Bundle {
	t.Helper()
	path := kgwbundle.ConfigDumpPath("ns", "p")
	m := baseManifest()
	m["replicas"] = []map[string]any{{"namespace": "ns", "pod": "p", "uid": "u", "role": "proxy", "ready": true}}
	m["items"] = []map[string]any{checkItem(len(checkReport)), {
		"path": path, "status": "ok", "contentType": "config-dump", "size": len(dump),
		"source": map[string]any{"namespace": "ns", "pod": "p", "uid": "u", "operation": "config-dump-eds", "identity": "verified"},
	}}
	return readArchive(t, m, map[string][]byte{path: []byte(dump)})
}

const listenersSection = `{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump","dynamic_listeners":[{"name":"l","active_state":{"listener":{"name":"l"}}}]}`

func TestProxiesParse(t *testing.T) {
	for _, tc := range []struct {
		name, dump, reason string
		eligible           bool
	}{
		{"whole", `{"configs":[` + listenersSection + `]}`, "", true},
		{"configs not a list", `{"configs":7}`, reasonDumpUnparsed, false},
		// A later section without a readable @type may be the last listeners section.
		{"unreadable later section", `{"configs":[` + listenersSection + `,7]}`, string(kgwbundle.ReasonListenersFallback), false},
		{"untyped later section", `{"configs":[` + listenersSection + `,{}]}`, string(kgwbundle.ReasonListenersFallback), false},
		{"unreadable earlier section", `{"configs":[7,` + listenersSection + `]}`, "", true},
		{"no list decodes", `{"configs":[{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump","dynamic_listeners":[],"static_listeners":"x"}]}`,
			string(kgwbundle.ReasonListenersUndecodable), false},
		// The static list is lost, the dynamic entry still counts.
		{"one list lost", `{"configs":[{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump","dynamic_listeners":[{"name":"l","error_state":{"details":"bad"}}],"static_listeners":"x"}]}`,
			string(kgwbundle.ReasonListenersSkipped), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, gaps := onlyProxy(t, dumpArchive(t, tc.dump))
			// A dump the parser can't read is not usable evidence.
			unparsed := tc.reason == reasonDumpUnparsed
			if p.Usable == unparsed || p.Reason != tc.reason {
				t.Errorf("proxy = %+v, want usable %v and reason %q", p, !unparsed, tc.reason)
			}
			if unparsed && (p.Error == "" || p.Sections != nil) {
				t.Errorf("unparsed dump = %+v, want its error and no sections", p)
			}
			// A lost list leaves the skipped count unknown, never a guess.
			if p.Sections != nil && (p.Sections.Skipped == nil) != (tc.name == "one list lost") {
				t.Errorf("skipped = %v", p.Sections.Skipped)
			}
			if (len(p.Listeners) > 0) != tc.eligible {
				t.Errorf("listeners = %+v, want eligible %v", p.Listeners, tc.eligible)
			}
			if (len(gaps) > 0) != (tc.reason != "") {
				t.Errorf("gaps = %+v", gaps)
			}
		})
	}
}

// TestNewReplicaGaps goes through New: replica gaps reach the coverage, and
// the recorded report and proxies are in the analysis.
func TestNewReplicaGaps(t *testing.T) {
	a := New(readFixture(t, "listener-section-missing"))
	want := Gap{Kind: GapReplica, Subject: "kgateway-system/http-a", Reason: string(kgwbundle.ReasonListenersMissing)}
	if a.Coverage.Verdict != VerdictIncomplete || !slices.Contains(a.Coverage.Gaps, want) {
		t.Errorf("coverage = %+v, want %+v", a.Coverage.Gaps, want)
	}
	if len(a.Proxies) != 1 || !a.Recorded.Usable || a.HasFinding() {
		t.Errorf("analysis = %+v", a)
	}

	a = New(readFixture(t, "listener-error-state"))
	if a.Coverage.Verdict != VerdictComplete || !a.HasFinding() {
		t.Errorf("error-state: verdict %q, finding %v", a.Coverage.Verdict, a.HasFinding())
	}
	out, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"bundle", "coverage", "recorded", "proxies", "notEvaluated"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("JSON lacks %q", k)
		}
	}
}
