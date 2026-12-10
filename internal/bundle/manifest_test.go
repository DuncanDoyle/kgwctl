package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

func TestManifestEnvelope(t *testing.T) {
	v := "5m"
	m := Manifest{
		Build:        BuildInfo{Version: "v1"},
		Flags:        []FlagValue{{Name: "--timeout", Value: &v}, {Name: "-n"}},
		Start:        time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC),
		Finalization: "complete",
		Items: []Item{{
			Path: "a.yaml", Source: pb.Source{Operation: pb.OpList, Identity: pb.IdentityVerified}, Status: pb.ItemOK,
		}},
	}
	var buf bytes.Buffer
	if err := WriteManifest(&buf, m); err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["schemaVersion"] == nil || env["kind"] != "BundleManifest" || env["item"] == nil {
		t.Fatalf("bad envelope: %s", buf.String())
	}
	item := env["item"].(map[string]any)
	if item["start"] != "2026-11-22T10:00:00Z" {
		t.Errorf("start = %v", item["start"])
	}
	for _, k := range []string{"sealed", "end", "context", "server", "replicas", "collectors", "excluded", "truncated", "itemsOmitted"} {
		if _, ok := item[k]; ok {
			t.Errorf("empty field %q not omitted", k)
		}
	}
	first := item["items"].([]any)[0].(map[string]any)
	if _, ok := first["capturedAt"]; ok {
		t.Error("zero capturedAt not omitted")
	}
	if first["source"].(map[string]any)["operation"] != "list" {
		t.Errorf("source = %v", first["source"])
	}
	flags := item["flags"].([]any)
	if _, ok := flags[1].(map[string]any)["value"]; ok {
		t.Error("name-only flag has a value")
	}
}

func bigManifest() Manifest {
	m := Manifest{Build: BuildInfo{Version: "v1", Commit: strings.Repeat("c", 1000)}, Finalization: "complete"}
	for i := range 100000 {
		m.Items = append(m.Items, Item{Path: fmt.Sprintf("ns/%d/obj.yaml", i), Size: int64(i), Status: pb.ItemOK})
	}
	for i := range 20000 {
		m.Replicas = append(m.Replicas, pb.Replica{Namespace: "ns", Pod: fmt.Sprintf("pod-%d", i), Role: pb.RoleProxy})
	}
	var unwatched, selectors []string
	for i := range 50000 {
		unwatched = append(unwatched, fmt.Sprintf("ns-%d", i))
	}
	for i := range 100 {
		selectors = append(selectors, fmt.Sprintf("k%d=%s", i, strings.Repeat("v", 300)))
	}
	m.Scope = pb.Scope{Namespace: "ns", Installs: []pb.Install{
		{Namespace: "kgateway-system", Deployment: "kgateway", Discovery: pb.DiscoveryScope{Mode: "selectors", Unwatched: unwatched}},
		{Namespace: "other", Deployment: "kgw", Discovery: pb.DiscoveryScope{Mode: "selectors", Selectors: selectors}},
	}}
	m.Excluded = []Exclusion{{Kind: "gateway.networking.k8s.io/HTTPRoute", Reason: pb.ExcludeScope, Count: 3}}
	return m
}

func encodedSize(t *testing.T, m Manifest) int {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteManifest(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Len()
}

func TestManifestBound(t *testing.T) {
	m := bigManifest()
	const limit = 1 << 20
	Bound(&m, limit)
	if n := encodedSize(t, m); n > limit {
		t.Fatalf("encoded %d > %d", n, limit)
	}
	if m.ItemsOmitted <= 0 || m.ReplicasOmitted <= 0 || m.Truncated {
		t.Errorf("omitted items=%d replicas=%d truncated=%v", m.ItemsOmitted, m.ReplicasOmitted, m.Truncated)
	}
	if m.ItemsOmitted+len(m.Items) != 100000 {
		t.Errorf("items %d + omitted %d != 100000", len(m.Items), m.ItemsOmitted)
	}
	d := m.Scope.Installs[0].Discovery
	if d.UnwatchedOmitted <= 0 || d.UnwatchedOmitted+len(d.Unwatched) != 50000 {
		t.Errorf("unwatched %d omitted %d", len(d.Unwatched), d.UnwatchedOmitted)
	}
	if s := m.Scope.Installs[1].Discovery; len(s.Selectors) != 64 || s.SelectorsOmitted != 36 {
		t.Errorf("selectors %d omitted %d, want 64 and 36", len(s.Selectors), s.SelectorsOmitted)
	}
	if len(m.Excluded) != 1 || m.Excluded[0].Count != 3 {
		t.Errorf("excluded cut: %v", m.Excluded)
	}
}

// TestManifestBoundOutsideBound cuts the outside-bound list like the workload
// namespaces, counting what it drops.
func TestManifestBoundOutsideBound(t *testing.T) {
	m := Manifest{Finalization: "complete", Scope: pb.Scope{Namespace: "team-a", OutsideBoundOmitted: 1}}
	for i := range 100000 {
		m.Scope.OutsideBound = append(m.Scope.OutsideBound, fmt.Sprintf("backend-%d", i))
	}
	const limit = 64 << 10
	Bound(&m, limit)
	if n := encodedSize(t, m); n > limit {
		t.Fatalf("encoded %d > %d", n, limit)
	}
	s := m.Scope
	if m.Truncated || len(s.OutsideBound) == 0 || s.OutsideBoundOmitted+len(s.OutsideBound) != 100001 {
		t.Errorf("truncated %v, outsideBound %d + omitted %d, want 100001 in all", m.Truncated, len(s.OutsideBound), s.OutsideBoundOmitted)
	}
}

func TestManifestBoundSelectors(t *testing.T) {
	m := bigManifest()
	Bound(&m, 0)
	// Selectors are cut on the wire, which counts the cut ones.
	d := toWire(m).Scope.Installs[1].Discovery
	if len(d.Selectors) != 64 || d.SelectorsOmitted != 36 || d.SelectorsClipped != 64 {
		t.Errorf("selectors %d omitted %d clipped %d", len(d.Selectors), d.SelectorsOmitted, d.SelectorsClipped)
	}
	for _, s := range d.Selectors {
		if len(s) > 256 {
			t.Fatalf("selector %d bytes", len(s))
		}
	}
	if len(m.Build.Commit) != 256 {
		t.Errorf("commit %d bytes", len(m.Build.Commit))
	}
}

func TestManifestBoundExcludedOverflow(t *testing.T) {
	var m Manifest
	for i := range 3000 {
		reason := pb.ExcludeScope
		if i%2 == 0 {
			reason = pb.ExcludeOwnership
		}
		m.Excluded = append(m.Excluded, Exclusion{Kind: fmt.Sprintf("g/K%d", i), Reason: reason, Count: 2})
	}
	Bound(&m, 0)
	if len(m.Excluded) > 1024 {
		t.Fatalf("%d entries", len(m.Excluded))
	}
	total := 0
	others := map[pb.ExcludeReason]int{}
	for _, e := range m.Excluded {
		total += e.Count
		if e.Kind == "other" {
			others[e.Reason]++
		}
	}
	if total != 6000 || others[pb.ExcludeScope] != 1 || others[pb.ExcludeOwnership] != 1 {
		t.Errorf("total %d others %v", total, others)
	}
}

func TestManifestBoundMinimal(t *testing.T) {
	m := bigManifest()
	for i := range 200 {
		m.Scope.Installs = append(m.Scope.Installs, pb.Install{Namespace: "n", Deployment: fmt.Sprintf("d%d", i)})
	}
	// An unbounded Context keeps the stripped manifest over the limit, which forces the fallback.
	m.Context = strings.Repeat("x", 100000)
	Bound(&m, 4096)
	if !m.Truncated {
		t.Fatal("expected minimal manifest")
	}
	if len(m.Items) != 0 || len(m.Replicas) != 0 || len(m.Collectors) != 0 || m.ItemsOmitted != 100000 || m.ReplicasOmitted != 20000 {
		t.Errorf("not minimal: %d %d %d", len(m.Items), len(m.Replicas), len(m.Collectors))
	}
	if len(m.Scope.Installs) != 64 || m.Scope.InstallsOmitted != 138 || m.Scope.Namespace != "ns" {
		t.Errorf("scope installs %d omitted %d", len(m.Scope.Installs), m.Scope.InstallsOmitted)
	}
	if len(m.Excluded) != 1 || m.Build.Version != "v1" || len(m.Build.Commit) > 256 {
		t.Errorf("minimal fields: %v %v", m.Excluded, m.Build)
	}
	if n := encodedSize(t, m); n > 1<<20 {
		t.Errorf("minimal manifest %d bytes, want under 1 MiB", n)
	}
}

func TestManifestBoundMinimalWorstCase(t *testing.T) {
	m := Manifest{Context: strings.Repeat("x", 4<<20), Finalization: strings.Repeat("f", 1000)}
	m.Build = BuildInfo{Version: strings.Repeat("<", 300), Commit: strings.Repeat("&", 300), Date: strings.Repeat(">", 300)}
	for range 1024 {
		m.Excluded = append(m.Excluded, Exclusion{Kind: strings.Repeat("<>&", 120), Reason: pb.ExcludeScope, Count: 1})
	}
	for range 64 {
		m.Scope.Installs = append(m.Scope.Installs, pb.Install{Namespace: strings.Repeat("<", 256), Deployment: strings.Repeat("&", 256)})
	}
	m.Scope.Namespace = strings.Repeat(">", 256)
	for range 32 {
		v := strings.Repeat("<", 256)
		m.Flags = append(m.Flags, FlagValue{Name: strings.Repeat("&", 256), Value: &v})
	}
	Bound(&m, 64<<10)
	if !m.Truncated {
		t.Fatal("expected minimal manifest")
	}
	if n := encodedSize(t, m); n >= 1<<20 {
		t.Errorf("minimal manifest %d bytes, want under 1 MiB", n)
	}
}

// foundManifest has n found installs, each with long selectors and Pods.
func foundManifest(n int) Manifest {
	m := Manifest{Finalization: "complete", Detection: &kgwbundle.Detection{Status: kgwbundle.DetectionComplete, Rejected: new(int)}}
	for i := range n {
		f := FoundInstall{ID: fmt.Sprintf("ns-%d.kgateway", i), Namespace: fmt.Sprintf("ns-%d", i), Deployment: "kgateway", UID: fmt.Sprintf("u-%d", i), Generation: 1,
			PodSelector: "app=kgateway,api-token=abcdef", ScopeSource: kgwbundle.ScopeFromPod,
			Discovery: pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"team=a", "api-token=abcdef", strings.Repeat("k", 300) + "=v"}}}
		for j := range 20 {
			f.Pods = append(f.Pods, kgwbundle.FoundPod{Name: fmt.Sprintf("kgateway-%d", j), UID: fmt.Sprintf("p-%d-%d", i, j), PodTemplateHash: "api-token=abcdef"})
		}
		m.Found = append(m.Found, f)
	}
	return m
}

// TestManifestBoundFound: found installs get the selectors' pattern pass and
// cut, and are dropped by prefix into foundOmitted; the minimal manifest counts
// them all and keeps no detection.
func TestManifestBoundFound(t *testing.T) {
	m := foundManifest(1000)
	const limit = 64 << 10
	Bound(&m, limit)
	if n := encodedSize(t, m); n > limit {
		t.Fatalf("encoded %d > %d", n, limit)
	}
	if m.Truncated || len(m.Found) == 0 || m.FoundOmitted+len(m.Found) != 1000 {
		t.Fatalf("truncated %v, found %d + omitted %d, want 1000", m.Truncated, len(m.Found), m.FoundOmitted)
	}
	w := toWire(m).Scope
	f := w.Found[0]
	if f.PodSelector != "app=kgateway,api-token=[redacted]" || f.Pods[0].PodTemplateHash != "api-token=[redacted]" ||
		f.Discovery.Selectors[1] != "api-token=[redacted]" || f.Discovery.SelectorsClipped != 1 || w.FoundOmitted != m.FoundOmitted {
		t.Errorf("wire found %+v, omitted %d", f, w.FoundOmitted)
	}

	m = foundManifest(3)
	m.Context = strings.Repeat("x", 100000)
	Bound(&m, 4096)
	if !m.Truncated || m.Found != nil || m.FoundOmitted != 3 || m.Detection != nil {
		t.Errorf("minimal: truncated %v, found %d, omitted %d, detection %+v", m.Truncated, len(m.Found), m.FoundOmitted, m.Detection)
	}
}

// TestManifestInstallFactsAdded: the facts add only scope keys; the rest of
// the manifest is byte for byte what it was (design §8).
func TestManifestInstallFactsAdded(t *testing.T) {
	decode := func(m Manifest) map[string]any {
		var b bytes.Buffer
		if err := WriteManifest(&b, m); err != nil {
			t.Fatal(err)
		}
		var env map[string]any
		if err := json.Unmarshal(b.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	base := populatedManifest()
	with := base
	with.Detection, with.Found, with.FoundOmitted = &kgwbundle.Detection{Status: kgwbundle.DetectionComplete, Rejected: new(int)}, foundManifest(2).Found, 1
	got := decode(with)
	scope := got["item"].(map[string]any)["scope"].(map[string]any)
	for _, k := range []string{"detection", "found", "foundOmitted"} {
		if _, ok := scope[k]; !ok {
			t.Errorf("scope has no %s", k)
		}
		delete(scope, k)
	}
	if want := decode(base); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest differs beyond the install facts:\ngot  %v\nwant %v", got, want)
	}
	// An empty Found is written; a nil one is not.
	with.Found = []FoundInstall{}
	if _, ok := decode(with)["item"].(map[string]any)["scope"].(map[string]any)["found"]; !ok {
		t.Error("empty found not written")
	}
}
