package bundleview

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
)

// readConformance reads a conformance archive by its path below
// testdata/conformance, such as "reader/refused-members".
func readConformance(t *testing.T, rel string) *kgwbundle.Bundle {
	t.Helper()
	f, err := os.Open(filepath.Join(filepath.Dir(fixtureDir(t)), rel+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := kgwbundle.Read(f, kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return b
}

// checkReport is a usable recorded check report without findings.
const checkReport = `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Check","item":{"installs":[]}}`

// incompleteReport is a usable report with one input that was not ok.
const incompleteReport = `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Check","item":{"installs":[],"incomplete":[{"input":"pods","state":"denied"}]}}`

// baseManifest is a whole format 1 manifest whose only item is checkReport,
// so readArchive(baseManifest(), nil) has no gap.
func baseManifest() map[string]any {
	return map[string]any{
		"formatVersion": 1,
		"finalization":  "complete",
		"memberLimit":   map[string]any{"limit": kgwbundle.MaxMembers, "refused": 0},
		"collectors":    collectors(nil),
		"items":         []map[string]any{checkItem(len(checkReport))},
		// A successful, empty proxy list: not a gap (design §3.3).
		"proxyInventory": map[string]any{"status": "ok", "replicas": 0},
	}
}

// noCollectors are the gaps of a format 1 manifest that records no collector.
func noCollectors() []Gap {
	var g []Gap
	for _, n := range RequiredCollectors {
		g = append(g, Gap{Kind: GapCollector, Subject: n, Reason: reasonNotRecorded})
	}
	return g
}

// collectors records every required collector ok, except those in set,
// which replace the entry of their name; a nil entry leaves the name out.
func collectors(set map[string]map[string]any) []map[string]any {
	var out []map[string]any
	for _, name := range RequiredCollectors {
		e, ok := set[name]
		switch {
		case !ok:
			out = append(out, map[string]any{"name": name, "status": "ok"})
		case e != nil:
			out = append(out, e)
		}
	}
	return out
}

func checkItem(size int) map[string]any {
	return map[string]any{"path": kgwbundle.CheckPath, "status": "ok", "contentType": "json", "size": size}
}

// readArchive reads an archive with manifest item, the default format
// metadata and members (checkReport at the check path unless members sets
// it). A nil member value leaves that file out.
func readArchive(t *testing.T, item any, members map[string][]byte) *kgwbundle.Bundle {
	t.Helper()
	manifest, err := json.Marshal(map[string]any{"schemaVersion": "v1alpha1", "kind": kgwbundle.ManifestKind, "item": item})
	if err != nil {
		t.Fatal(err)
	}
	all := map[string][]byte{
		kgwbundle.ManifestFile:   manifest,
		kgwbundle.ErrorsFile:     {},
		kgwbundle.RunLogFile:     {},
		kgwbundle.RedactionsFile: []byte(`{"files":[],"filesOmitted":0}`),
		kgwbundle.CheckPath:      []byte(checkReport),
	}
	maps.Copy(all, members)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, name := range slices.Sorted(maps.Keys(all)) {
		data := all[name]
		if data == nil {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: "b/" + name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := kgwbundle.Read(&buf, kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return b
}

func checkGaps(t *testing.T, c Coverage, want []Gap) {
	t.Helper()
	if want == nil {
		want = []Gap{}
	}
	if !reflect.DeepEqual(c.Gaps, want) {
		t.Errorf("gaps:\n got %+v\nwant %+v", c.Gaps, want)
	}
	wantVerdict := VerdictIncomplete
	if len(want) == 0 {
		wantVerdict = VerdictComplete
	}
	if c.Verdict != wantVerdict {
		t.Errorf("verdict = %q, want %q", c.Verdict, wantVerdict)
	}
}

var (
	recordsGap  = func(n int) Gap { return Gap{Kind: GapRecords, Reason: reasonNotOK, Count: n} }
	unusableGap = func(n int) Gap { return Gap{Kind: GapUnusable, Reason: reasonNotEvidence, Count: n} }
	partialGap  = func(name string) Gap { return Gap{Kind: GapCollector, Subject: name, Reason: "partial"} }
	cutGap      = func(counter string, n int) Gap {
		return Gap{Kind: GapManifest, Subject: counter, Reason: reasonCut, Count: n}
	}
	noCheckGap     = Gap{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(kgwbundle.ReasonNoRecord)}
	noInventoryGap = Gap{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonNotRecorded}
)

// TestCoverageFixtures applies the gap rule to the conformance fixtures.
// Replica listener gaps are left to the proxies section, so the listener
// fixtures read complete here.
func TestCoverageFixtures(t *testing.T) {
	missing := func() []Gap {
		var g []Gap
		for _, in := range []string{kgwbundle.InputNamespaces, kgwbundle.InputEndpointSlices, kgwbundle.InputBackendServices,
			kgwbundle.InputServedKinds, kgwbundle.InputGatewayAPICRDs, kgwbundle.InputCheckProducer} {
			g = append(g, Gap{Kind: GapMissingInput, Subject: in, Reason: reasonFormat0})
		}
		return g
	}
	cases := []struct {
		name string
		want []Gap
	}{
		{"writer/clean", nil},
		{"writer/no-endpoints", nil},
		{"writer/proxy-list-empty", nil},
		{"writer/outside-bound", nil},
		{"writer/dump-with-redactions", nil},
		{"writer/rejected-listener", nil},
		{"writer/listener-section-missing", nil},
		{"writer/v0.1.1", missing()},
		{"writer/reader-role-only", []Gap{recordsGap(7), partialGap("version"), partialGap("logs"), partialGap("proxy-admin")}},
		{"writer/partial-discovery", []Gap{recordsGap(3), partialGap("resources"), partialGap("install"), partialGap("api")}},
		{"writer/identity-changed", []Gap{unusableGap(4)}},
		{"writer/truncated-ok-log", []Gap{unusableGap(1)}},
		{"writer/dump-too-deep", []Gap{unusableGap(1)}},
		{"writer/dropped-oversize-dump", []Gap{recordsGap(1), partialGap("proxy-admin")}},
		// The failed list is a record and the manifest's outcome; both are shown.
		{"writer/proxy-inventory-failed", []Gap{recordsGap(1), {Kind: GapManifest, Subject: "proxyInventory", Reason: "failed"}}},
		{"writer/cut-manifest", []Gap{recordsGap(4096), partialGap("error-items"), cutGap("items", 4)}},
		{"writer/bounded-manifest", []Gap{recordsGap(3596), partialGap("long-a"), partialGap("long-b"), cutGap("items", 3404),
			{Kind: GapMetadata, Subject: kgwbundle.ErrorsFile, Reason: reasonClipped}}},
		// The reader fixtures are synthetic and record no collector and no proxy inventory.
		{"reader/refused-members", slices.Concat([]Gap{recordsGap(2)}, noCollectors(), []Gap{cutGap("items", 1),
			{Kind: GapManifest, Subject: "memberLimit", Reason: reasonRefused, Count: 2}, noInventoryGap, noCheckGap})},
		{"reader/outside-bound-cut", slices.Concat(noCollectors(), []Gap{cutGap("outsideBound", 3), noInventoryGap, noCheckGap})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkGaps(t, newCoverage(readConformance(t, tc.name), nil), tc.want)
		})
	}
}

// TestCoverageItems lists each record that is not evidence, with why.
func TestCoverageItems(t *testing.T) {
	c := newCoverage(readConformance(t, "writer/identity-changed"), nil)
	if len(c.Items) != 4 {
		t.Fatalf("items = %+v", c.Items)
	}
	want := ItemCoverage{Path: "proxies/kgateway-system/http-replaced/certs.json", Status: "ok",
		Evidence: string(kgwbundle.ReasonIdentityNotVerified)}
	if c.Items[0] != want {
		t.Errorf("item = %+v, want %+v", c.Items[0], want)
	}

	c = newCoverage(readConformance(t, "writer/reader-role-only"), nil)
	want = ItemCoverage{Path: "proxies/kgateway-system/http-a/server_info.json", Status: "denied", Reason: "403 Forbidden (Forbidden)"}
	if len(c.Items) != 7 || c.Items[0] != want {
		t.Errorf("items = %+v", c.Items)
	}

	// D-039: a payload that fails the shared decode is an unusable item.
	c = newCoverage(readConformance(t, "payload/deep-json"), nil)
	want = ItemCoverage{Path: "cluster/version.json", Status: "ok", Evidence: string(kgwbundle.ReasonUndecodable)}
	i := slices.IndexFunc(c.Items, func(it ItemCoverage) bool { return it.Path == want.Path })
	if i < 0 {
		t.Fatalf("items = %+v", c.Items)
	}
	got := c.Items[i]
	if !strings.Contains(got.Error, "nesting too deep") {
		t.Errorf("error = %q", got.Error)
	}
	got.Error = ""
	if got != want || !slices.Contains(c.Gaps, unusableGap(1)) {
		t.Errorf("item = %+v, gaps %+v", got, c.Gaps)
	}
	c = newCoverage(readConformance(t, "payload/yaml-aliases"), nil)
	if !slices.Contains(c.Gaps, unusableGap(1)) {
		t.Errorf("yaml aliases gaps = %+v", c.Gaps)
	}
}

// TestCoverageDetail checks the parts of coverage beside the gaps.
func TestCoverageDetail(t *testing.T) {
	c := newCoverage(readConformance(t, "writer/partial-discovery"), nil)
	if i := slices.IndexFunc(c.Collectors, func(c Collector) bool { return c.Name == "api" }); i < 0 || c.Collectors[i].Status != "partial" {
		t.Errorf("collectors = %+v", c.Collectors)
	}
	want := []Metadata{
		{Name: kgwbundle.ManifestFile, Present: true, Valid: true},
		{Name: kgwbundle.ErrorsFile, Present: true, Valid: true},
		{Name: kgwbundle.RedactionsFile, Present: true, Valid: true},
		{Name: kgwbundle.RunLogFile, Present: true, Valid: true},
	}
	if !reflect.DeepEqual(c.Metadata, want) || c.Finalization != "complete" || c.Missing != nil {
		t.Errorf("metadata %+v, finalization %q, missing %v", c.Metadata, c.Finalization, c.Missing)
	}

	// Format 0 records no member limit, and lists what it lacks.
	c = newCoverage(readConformance(t, "writer/v0.1.1"), nil)
	if c.MemberLimit != nil || len(c.Missing) != 6 {
		t.Errorf("memberLimit %+v, missing %v", c.MemberLimit, c.Missing)
	}
}

// TestCoverageMemberLimit reads memberLimit from bounded manifests whose
// item records were cut: it survives the cut, and refusals are a gap.
func TestCoverageMemberLimit(t *testing.T) {
	c := newCoverage(readConformance(t, "writer/bounded-manifest"), nil)
	if c.MemberLimit == nil || *c.MemberLimit != (MemberLimit{Limit: kgwbundle.MaxMembers}) || c.Omissions.Items != 3404 {
		t.Errorf("memberLimit %+v, omissions %+v", c.MemberLimit, c.Omissions)
	}
	c = newCoverage(readConformance(t, "reader/refused-members"), nil)
	if c.MemberLimit == nil || *c.MemberLimit != (MemberLimit{Limit: kgwbundle.MaxMembers, Refused: 2}) || c.Omissions.Items != 1 {
		t.Errorf("memberLimit %+v, omissions %+v", c.MemberLimit, c.Omissions)
	}
}

// TestCoverageRule covers the gap rule on archives no writer fixture has.
func TestCoverageRule(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(m map[string]any)
		members map[string][]byte
		want    []Gap
	}{
		{name: "whole", want: nil},
		// Untrusted input could hide refusals by leaving the limit out.
		{name: "format 1 without memberLimit",
			edit: func(m map[string]any) { delete(m, "memberLimit") },
			want: []Gap{{Kind: GapManifest, Subject: "memberLimit", Reason: reasonNotRecorded}}},
		{name: "check report incomplete",
			members: map[string][]byte{kgwbundle.CheckPath: []byte(incompleteReport)},
			edit:    func(m map[string]any) { m["items"] = []map[string]any{checkItem(len(incompleteReport))} },
			want:    []Gap{{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: reasonIncomplete, Count: 1}}},
		{name: "check report not a Check",
			members: map[string][]byte{kgwbundle.CheckPath: []byte(`{"kind":"Other","item":{}}`)},
			edit:    func(m map[string]any) { m["items"] = []map[string]any{checkItem(len(`{"kind":"Other","item":{}}`))} },
			want: []Gap{unusableGap(1),
				{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(kgwbundle.ReasonInvalidPayload)}}},
		{name: "check report missing",
			members: map[string][]byte{kgwbundle.CheckPath: nil},
			edit:    func(m map[string]any) { delete(m, "items") },
			want:    []Gap{noCheckGap}},
		{name: "check skipped",
			members: map[string][]byte{kgwbundle.CheckPath: nil},
			edit: func(m map[string]any) {
				m["collectors"] = collectors(map[string]map[string]any{"check": {"name": "check", "status": "skipped", "reason": "flag"}})
				delete(m, "items")
			},
			want: []Gap{{Kind: GapCollector, Subject: "check", Reason: "skipped"}, noCheckGap}},
		{name: "late results",
			edit: func(m map[string]any) {
				m["collectors"] = collectors(map[string]map[string]any{"check": {"name": "check", "status": "ok", "late": 2}})
			},
			want: []Gap{{Kind: GapCollector, Subject: "check", Reason: reasonLate, Count: 2}}},
		{name: "not finalized",
			edit: func(m map[string]any) { m["finalization"] = "deadline" },
			want: []Gap{{Kind: GapManifest, Subject: "finalization", Reason: "deadline"}}},
		{name: "finalization not recorded",
			edit: func(m map[string]any) { delete(m, "finalization") },
			want: []Gap{{Kind: GapManifest, Subject: "finalization", Reason: reasonNotRecorded}}},
		{name: "placeholder",
			members: map[string][]byte{kgwbundle.CheckPath: nil},
			edit:    func(m map[string]any) { delete(m, "items"); delete(m, "collectors"); m["truncated"] = true },
			want:    []Gap{{Kind: GapManifest, Subject: "truncated", Reason: reasonTruncated}, noCheckGap}},
		{name: "replicas cut",
			edit: func(m map[string]any) { m["replicasOmitted"] = 2 },
			want: []Gap{cutGap("replicas", 2)}},
		{name: "discovery selectors cut",
			edit: func(m map[string]any) {
				m["scope"] = map[string]any{"installs": []map[string]any{{"namespace": "a", "deployment": "b",
					"discovery": map[string]any{"mode": "selectors", "selectors": []string{"x"}, "selectorsOmitted": 3}}}}
			},
			want: []Gap{cutGap("discoverySelectors", 3)}},
		// Counters whose sum would overflow int still each make a gap; the count saturates.
		{name: "discovery counters that overflow a sum",
			edit: func(m map[string]any) {
				install := func(name string) map[string]any {
					return map[string]any{"namespace": "a", "deployment": name, "discovery": map[string]any{"mode": "selectors",
						"selectors": []string{"x"}, "selectorsOmitted": math.MaxInt, "unwatchedOmitted": math.MaxInt}}
				}
				m["scope"] = map[string]any{"installs": []map[string]any{install("b"), install("c")}}
			},
			want: []Gap{cutGap("discoverySelectors", math.MaxInt), cutGap("discoveryUnwatched", math.MaxInt)}},
		{name: "duplicate dropped record",
			edit: func(m map[string]any) {
				m["items"] = []map[string]any{checkItem(len(checkReport)), {"path": kgwbundle.CheckPath, "status": "dropped", "reason": "duplicate"}}
			},
			want: []Gap{recordsGap(1)}},
		{name: "inconsistent",
			edit: func(m map[string]any) { m["items"] = []map[string]any{checkItem(len(checkReport) + 1)} },
			want: []Gap{unusableGap(1), {Kind: GapUnlisted, Reason: reasonUnlisted, Count: 1},
				{Kind: GapCheckReport, Subject: kgwbundle.CheckPath, Reason: string(kgwbundle.ReasonInconsistent)}}},
		{name: "unlisted member",
			members: map[string][]byte{"extra/file.txt": []byte("x")},
			want:    []Gap{{Kind: GapUnlisted, Reason: reasonUnlisted, Count: 1}}},
		{name: "redactions missing",
			members: map[string][]byte{kgwbundle.RedactionsFile: nil},
			want:    []Gap{{Kind: GapMetadata, Subject: kgwbundle.RedactionsFile, Reason: reasonMissing}}},
		{name: "redactions invalid",
			members: map[string][]byte{kgwbundle.RedactionsFile: []byte(`{`)},
			want:    []Gap{{Kind: GapMetadata, Subject: kgwbundle.RedactionsFile, Reason: reasonInvalid}}},
		// R20: a footer entry listed in part loses redaction facts, as a clipped footer does.
		{name: "redactions entry partial",
			members: map[string][]byte{kgwbundle.RedactionsFile: []byte(`{"files":[{"path":"check/check.json","findings":[` +
				`{"rule":"key-name","location":"x","count":1}],"findingsOmitted":2}],"filesOmitted":0}`)},
			want: []Gap{{Kind: GapMetadata, Subject: kgwbundle.RedactionsFile, Reason: reasonPartial}}},
		{name: "redactions entry malformed",
			members: map[string][]byte{kgwbundle.RedactionsFile: []byte(`{"files":[{"path":"check/check.json","findings":[7]}],"filesOmitted":0}`)},
			want:    []Gap{{Kind: GapMetadata, Subject: kgwbundle.RedactionsFile, Reason: reasonPartial}}},
		// A format 1 writer records every built-in collector, skipped ones included.
		{name: "collector not recorded",
			edit: func(m map[string]any) { m["collectors"] = collectors(map[string]map[string]any{"proxy-admin": nil}) },
			want: []Gap{{Kind: GapCollector, Subject: "proxy-admin", Reason: reasonNotRecorded}}},
		{name: "no collectors", edit: func(m map[string]any) { delete(m, "collectors") }, want: noCollectors()},
		// A cut collectors list is a manifest gap; the cut names are not guessed.
		{name: "collectors cut",
			edit: func(m map[string]any) { delete(m, "collectors"); m["collectorsOmitted"] = 10 },
			want: []Gap{cutGap("collectors", 10)}},
		// T4: a format 1 manifest records the proxy list's outcome, also on success.
		{name: "proxy inventory not recorded",
			edit: func(m map[string]any) { delete(m, "proxyInventory") },
			want: []Gap{{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonNotRecorded}}},
		{name: "proxy inventory failed",
			edit: func(m map[string]any) { m["proxyInventory"] = map[string]any{"status": "denied", "replicas": 0} },
			want: []Gap{{Kind: GapManifest, Subject: "proxyInventory", Reason: "denied"}}},
		// N1: an outcome without a usable count or status proves nothing.
		{name: "proxy inventory count absent",
			edit: func(m map[string]any) { m["proxyInventory"] = map[string]any{"status": "ok"} },
			want: []Gap{{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonInvalid}}},
		{name: "proxy inventory unknown status",
			edit: func(m map[string]any) { m["proxyInventory"] = map[string]any{"status": "fine", "replicas": 0} },
			want: []Gap{{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonInvalid}}},
		{name: "proxy inventory count differs",
			edit: func(m map[string]any) { m["proxyInventory"] = map[string]any{"status": "ok", "replicas": 2} },
			want: []Gap{{Kind: GapManifest, Subject: "proxyInventory", Reason: reasonCountDiffers, Count: 2}}},
		{name: "proxy inventory count matches the replicas",
			edit: func(m map[string]any) {
				m["proxyInventory"] = map[string]any{"status": "ok", "replicas": 1}
				m["replicas"] = []map[string]any{{"namespace": "ns", "pod": "p", "uid": "u", "role": "proxy", "ready": true}}
			},
			// Replica gaps come from the proxies section, which this test leaves out.
			want: nil},
		// Replicas cut from the manifest can't be counted, and the cut is its own gap.
		{name: "proxy inventory with replicas cut",
			edit: func(m map[string]any) {
				m["proxyInventory"] = map[string]any{"status": "ok", "replicas": 2}
				m["replicasOmitted"] = 2
			},
			want: []Gap{cutGap("replicas", 2)}},
		{name: "run log clipped",
			members: map[string][]byte{kgwbundle.RunLogFile: []byte("x\n" + kgwbundle.TruncationPrefix + "cap]\n")},
			want:    []Gap{{Kind: GapMetadata, Subject: kgwbundle.RunLogFile, Reason: reasonClipped}}},
		{name: "exclusions are not gaps",
			edit: func(m map[string]any) {
				m["excluded"] = []map[string]any{{"kind": "core/Secret", "reason": "scope", "count": 3}}
				m["scope"] = map[string]any{"namespace": "default", "outsideBound": []string{"backend"}}
			},
			want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseManifest()
			if tc.edit != nil {
				tc.edit(m)
			}
			checkGaps(t, newCoverage(readArchive(t, m, tc.members), nil), tc.want)
		})
	}
}

// TestClippedManifestUncovered: a clipped manifest with no manifest gap is a
// gap of its own; one with a manifest gap adds nothing.
func TestClippedManifestUncovered(t *testing.T) {
	if !clippedManifestUncovered(nil) {
		t.Error("clip alone: want a gap")
	}
	if !clippedManifestUncovered([]Gap{{Kind: GapMetadata, Subject: "run.log"}}) {
		t.Error("clip with only a metadata gap: want a gap")
	}
	if clippedManifestUncovered([]Gap{{Kind: GapManifest, Subject: "selectorsOmitted"}}) {
		t.Error("clip with a manifest gap: want no extra gap")
	}
}

// TestCoverageClippedManifest proves each counter that makes the module call
// manifest.json clipped is a manifest gap of its own, so the clipped signal
// adds no gap for them; the signal alone would.
func TestCoverageClippedManifest(t *testing.T) {
	install := func(discovery map[string]any) map[string]any {
		return map[string]any{"installs": []map[string]any{{"namespace": "a", "deployment": "b", "discovery": discovery}}}
	}
	for name, edit := range map[string]func(m map[string]any){
		"itemsOmitted":              func(m map[string]any) { m["itemsOmitted"] = 1 },
		"replicasOmitted":           func(m map[string]any) { m["replicasOmitted"] = 1 },
		"collectorsOmitted":         func(m map[string]any) { m["collectorsOmitted"] = 1 },
		"truncated":                 func(m map[string]any) { m["truncated"] = true },
		"installsOmitted":           func(m map[string]any) { m["scope"] = map[string]any{"installsOmitted": 1} },
		"workloadNamespacesOmitted": func(m map[string]any) { m["scope"] = map[string]any{"workloadNamespacesOmitted": 1} },
		"outsideBoundOmitted":       func(m map[string]any) { m["scope"] = map[string]any{"outsideBoundOmitted": 1} },
		"selectorsOmitted": func(m map[string]any) {
			m["scope"] = install(map[string]any{"mode": "selectors", "selectorsOmitted": 1})
		},
		"unwatchedOmitted": func(m map[string]any) { m["scope"] = install(map[string]any{"mode": "all", "unwatchedOmitted": 1}) },
	} {
		t.Run(name, func(t *testing.T) {
			m := baseManifest()
			edit(m)
			b := readArchive(t, m, nil)
			if !b.Metadata(kgwbundle.ManifestFile).Clipped {
				t.Fatal("the module does not call this manifest clipped")
			}
			c := newCoverage(b, nil)
			if !slices.ContainsFunc(c.Gaps, func(g Gap) bool { return g.Kind == GapManifest }) {
				t.Errorf("no manifest gap: %+v", c.Gaps)
			}
			if slices.ContainsFunc(c.Gaps, func(g Gap) bool { return g.Kind == GapMetadata }) {
				t.Errorf("clipped metadata gap beside a manifest gap: %+v", c.Gaps)
			}
		})
	}
}

// TestCoverageExclusions shows exclusions without making them gaps.
func TestCoverageExclusions(t *testing.T) {
	m := baseManifest()
	m["excluded"] = []map[string]any{{"kind": "core/Secret", "reason": "scope", "count": 3}}
	c := newCoverage(readArchive(t, m, nil), nil)
	if want := []Exclusion{{Kind: "core/Secret", Reason: "scope", Count: 3}}; !reflect.DeepEqual(c.Exclusions, want) {
		t.Errorf("exclusions = %+v, want %+v", c.Exclusions, want)
	}
}

// TestCoverageReplicaGaps is the seam the proxies section fills: a replica
// gap makes an otherwise whole bundle incomplete.
func TestCoverageReplicaGaps(t *testing.T) {
	g := Gap{Kind: GapReplica, Subject: "kgateway-system/http-a", Reason: string(kgwbundle.ReasonListenersMissing)}
	checkGaps(t, newCoverage(readConformance(t, "writer/clean"), []Gap{g}), []Gap{g})
}

// TestCoverageJSON pins the §6.3 coverage field names and notEvaluated.
func TestCoverageJSON(t *testing.T) {
	a := New(readConformance(t, "writer/clean"))
	data, err := json.Marshal(map[string]any{"coverage": a.Coverage, "notEvaluated": a.NotEvaluated})
	if err != nil {
		t.Fatal(err)
	}
	var cov struct {
		Coverage     map[string]json.RawMessage `json:"coverage"`
		NotEvaluated []string                   `json:"notEvaluated"`
	}
	if err := json.Unmarshal(data, &cov); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(cov.Coverage))
	wantKeys := []string{"collectors", "finalization", "gaps", "items", "lists", "memberLimit", "metadata", "omissions", "proxyInventory",
		"unknownFacts", "verdict"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Errorf("coverage keys = %v, want %v", keys, wantKeys)
	}
	for k, want := range map[string]string{"verdict": `"complete"`, "gaps": `[]`, "items": `[]`,
		"memberLimit": `{"limit":200000,"refused":0}`, "unknownFacts": `[]`} {
		if got := string(cov.Coverage[k]); got != want {
			t.Errorf("%s = %s, want %s", k, got, want)
		}
	}
	if want := []string{"offline-branches-unsupported", "logs", "stats", "metrics", "proxy-admin"}; !reflect.DeepEqual(cov.NotEvaluated, want) {
		t.Errorf("notEvaluated = %v, want %v", cov.NotEvaluated, want)
	}
}

// TestCoverageFacts: lists that prove nothing and unknown writer facts are
// shown, and never change the verdict (design §14.2).
func TestCoverageFacts(t *testing.T) {
	window := map[string]any{"start": "2026-01-02T03:04:00Z", "end": "2026-01-02T03:04:01Z"}
	outcome := func(id, group, resource, kind, domain, ns, status, reason string, n int) map[string]any {
		o := map[string]any{"id": id, "group": group, "version": "v1", "resource": resource, "kind": kind,
			"domain": domain, "shape": "object", "status": status}
		if ns != "" {
			o["namespace"] = ns
		}
		if reason != "" {
			o["reason"], o["pages"], o["bodyReceived"] = reason, 0, false
		} else {
			o["pages"], o["bodyReceived"], o["listed"], o["written"], o["members"], o["observed"] = 1, true, n, n, n, window
		}
		return o
	}
	found := func(ns string, selected bool, d map[string]any) map[string]any {
		return map[string]any{"id": ns + ".kgateway", "namespace": ns, "deployment": "kgateway", "uid": "u-" + ns, "generation": 1,
			"selected": selected, "discovery": d, "scopeSource": "template"}
	}
	clipped := map[string]any{"mode": "selectors", "selectors": []string{"team=a"}, "selectorsClipped": 1}
	all := map[string]any{"mode": "all"}
	cases := []struct {
		name    string
		edit    func(m map[string]any)
		lists   []ListCoverage
		unknown []UnknownFact
		// gaps are the manifest gaps the case has anyway; nil for the others.
		gaps []Gap
	}{
		{"no guarantee", func(map[string]any) {}, nil, []UnknownFact{
			{Fact: FactLists, Reason: string(kgwbundle.ReasonNotGuaranteed)},
			{Fact: FactInstallDetection, Reason: string(kgwbundle.ReasonNotGuaranteed)},
			{Fact: FactLabelsMarked, Reason: string(kgwbundle.ReasonNotGuaranteed)}}, nil},
		{"facts", func(m map[string]any) {
			m["guarantees"] = []string{"lists", "install-detection", "labels-marked"}
			bad := outcome("l4", "", "services", "Service", "namespace", "a", "complete", "", 0)
			delete(bad, "pages")
			m["lists"] = []any{
				// An empty built-in list proves its domain empty, so it is not shown.
				outcome("l1", "", "pods", "Pod", "namespace", "a", "complete", "", 0),
				outcome("l2", "gateway.networking.k8s.io", "httproutes", "HTTPRoute", "all-namespaces", "", "complete", "", 0),
				outcome("l3", "", "services", "Service", "namespace", "b", "denied", "no-body", 0),
				bad,
			}
			m["listsOmitted"] = 2
			m["scope"] = map[string]any{
				"installs":  []any{map[string]any{"namespace": "kgw", "deployment": "kgateway", "discovery": clipped}},
				"detection": map[string]any{"status": "complete", "rejected": 1, "observed": window},
				"found":     []any{found("kgw", true, clipped), found("other", false, all)},
			}
		}, []ListCoverage{
			{ID: "l2", Resource: "gateway.networking.k8s.io/v1/httproutes", Domain: "all-namespaces", Status: "complete",
				Reason: string(kgwbundle.ReasonListEmpty)},
			{ID: "l3", Resource: "v1/services", Domain: "namespace", Namespace: "b", Status: "denied", ListReason: "no-body",
				Reason: string(kgwbundle.ReasonListStatus)},
		}, []UnknownFact{
			{Fact: FactLists, Reason: reasonCut, Count: 2},
			{Fact: FactLists, Reason: reasonInvalidOutcome, Count: 1},
			{Fact: FactInstallDetection, Reason: string(kgwbundle.ReasonRejected)},
			{Fact: FactDiscovery, Subject: "kgw/kgateway", Reason: reasonSelectorsClip},
		}, []Gap{{Kind: GapMetadata, Subject: kgwbundle.ManifestFile, Reason: reasonClipped}}},
		{"truncated", func(m map[string]any) {
			m["guarantees"] = []string{"lists", "labels-marked"}
			m["truncated"] = true
		}, nil, []UnknownFact{
			{Fact: FactLists, Reason: reasonUnreadable},
			{Fact: FactInstallDetection, Reason: string(kgwbundle.ReasonNotGuaranteed)}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseManifest()
			tc.edit(m)
			c := newCoverage(readArchive(t, m, nil), nil)
			if !reflect.DeepEqual(c.Lists, tc.lists) {
				t.Errorf("lists:\n got %+v\nwant %+v", c.Lists, tc.lists)
			}
			if !reflect.DeepEqual(c.UnknownFacts, tc.unknown) {
				t.Errorf("unknown facts:\n got %+v\nwant %+v", c.UnknownFacts, tc.unknown)
			}
			// The facts add no gap: a listsOmitted cut clips the manifest, which was a gap before them.
			if m["truncated"] == nil {
				checkGaps(t, c, tc.gaps)
			}
		})
	}
}

// TestCoverageFactsFixtures shows the writer facts of conformance fixtures
// from the current and an older writer.
func TestCoverageFactsFixtures(t *testing.T) {
	notGuaranteed := string(kgwbundle.ReasonNotGuaranteed)
	cases := []struct {
		name    string
		unknown []UnknownFact
	}{
		{"writer/v0.2.x", []UnknownFact{{Fact: FactLists, Reason: notGuaranteed},
			{Fact: FactInstallDetection, Reason: notGuaranteed}, {Fact: FactLabelsMarked, Reason: notGuaranteed}}},
		{"writer/clean", []UnknownFact{}},
		{"writer/install-selector-clipped", []UnknownFact{{Fact: FactDiscovery, Subject: "kgw-clip/kgateway", Reason: reasonSelectorsClip}}},
		{"writer/install-rejected-candidate", []UnknownFact{{Fact: FactInstallDetection, Reason: string(kgwbundle.ReasonRejected)}}},
		{"writer/install-input-unavailable", []UnknownFact{{Fact: FactInstallDetection, Reason: string(kgwbundle.ReasonDetectionIncomplete)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCoverage(readConformance(t, tc.name), nil)
			if !reflect.DeepEqual(c.UnknownFacts, tc.unknown) {
				t.Errorf("unknown facts:\n got %+v\nwant %+v", c.UnknownFacts, tc.unknown)
			}
			// The current writer's empty custom-resource lists are shown; nothing else here fails to prove.
			if (c.Lists == nil) != (tc.name == "writer/v0.2.x") ||
				slices.ContainsFunc(c.Lists, func(l ListCoverage) bool { return l.Reason != string(kgwbundle.ReasonListEmpty) }) {
				t.Errorf("lists %+v", c.Lists)
			}
		})
	}
}
