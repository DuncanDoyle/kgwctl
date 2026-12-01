package bundleview

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
)

// fixtureDir is the kgwbundle module's writer-produced conformance fixtures.
func fixtureDir(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/DuncanDoyle/kgwbundle").Output()
	if err != nil {
		t.Fatalf("go list kgwbundle: %v", err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "testdata", "conformance", "writer")
}

func readFixture(t *testing.T, name string) *kgwbundle.Bundle {
	t.Helper()
	f, err := os.Open(filepath.Join(fixtureDir(t), name+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := kgwbundle.Read(f, kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return b
}

// readManifest reads an archive that holds only manifest.json with item.
func readManifest(t *testing.T, item any) *kgwbundle.Bundle {
	t.Helper()
	data, err := json.Marshal(map[string]any{"schemaVersion": "v1alpha1", "kind": kgwbundle.ManifestKind, "item": item})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: "b/" + kgwbundle.ManifestFile, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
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

func ptr[T any](v T) *T { return &v }

var captured = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fixtureInstall is the one install every writer fixture records.
var fixtureInstall = []Install{{Namespace: "kgateway-system", Deployment: "kgateway", Chosen: "detected", Discovery: "all"}}

func TestHeaderFixtures(t *testing.T) {
	cases := []struct {
		fixture string
		want    Header
	}{
		{"v0.1.1", Header{
			Format:   0,
			Producer: Producer{Version: "v0.1.1", Commit: "341fc9c"},
			Capture:  Capture{Start: captured, End: captured},
			Scope: Scope{AllControllers: ptr(false), NoEndpoints: ptr(false), Installs: fixtureInstall,
				WorkloadNamespaces: []string{"default", "kgateway-system"},
				// Format 0 does not record the namespaces a -n bound leaves out.
				Unknown: []string{fieldOutsideBound}},
		}},
		{"clean", Header{
			Format:   1,
			Producer: Producer{Version: "v0.1.0", Commit: "a1b2c3d"},
			Capture:  Capture{Start: captured, End: captured},
			Scope: Scope{AllControllers: ptr(false), NoEndpoints: ptr(false), Installs: fixtureInstall,
				WorkloadNamespaces: []string{"default", "kgateway-system"}},
		}},
		{"no-endpoints", Header{
			Format:   1,
			Producer: Producer{Version: "v0.1.0", Commit: "a1b2c3d"},
			Capture:  Capture{Start: captured, End: captured},
			Scope: Scope{AllControllers: ptr(false), NoEndpoints: ptr(true), Installs: fixtureInstall,
				WorkloadNamespaces: []string{"default", "kgateway-system"}},
		}},
		{"outside-bound", Header{
			Format:   1,
			Producer: Producer{Version: "v0.1.0", Commit: "a1b2c3d"},
			Capture:  Capture{Start: captured, End: captured},
			Scope: Scope{Namespace: "default", AllControllers: ptr(false), NoEndpoints: ptr(false), Installs: fixtureInstall,
				WorkloadNamespaces: []string{"default", "kgateway-system"}, OutsideBound: []string{"backend"}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			got := New(readFixture(t, tc.fixture)).Bundle
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("header:\n got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestHeaderJSON pins the §6.3 field names, and that a field a format 0
// bundle lacks is absent rather than zero.
func TestHeaderJSON(t *testing.T) {
	got, err := json.Marshal(struct {
		Bundle Header `json:"bundle"`
	}{New(readFixture(t, "v0.1.1")).Bundle})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"bundle":{"format":0,"producer":{"version":"v0.1.1","commit":"341fc9c"},` +
		`"capture":{"start":"2026-01-02T03:04:05Z","end":"2026-01-02T03:04:05Z"},` +
		`"scope":{"allControllers":false,"noEndpoints":false,` +
		`"installs":[{"namespace":"kgateway-system","deployment":"kgateway","chosen":"detected","discovery":"all"}],` +
		`"workloadNamespaces":["default","kgateway-system"],"unknown":["outsideBound"]}}}`
	if string(got) != want {
		t.Errorf("json:\n got %s\nwant %s", got, want)
	}
}

func TestHeaderFlags(t *testing.T) {
	cases := []struct {
		name  string
		flags []map[string]any
		want  *bool
	}{
		{"absent means off", nil, ptr(false)},
		{"set", []map[string]any{{"name": "no-endpoints", "value": "true"}}, ptr(true)},
		{"set false", []map[string]any{{"name": "no-endpoints", "value": "false"}}, ptr(false)},
		{"name only", []map[string]any{{"name": "no-endpoints"}}, nil},
		{"unparsable", []map[string]any{{"name": "no-endpoints", "value": "maybe"}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := New(readManifest(t, map[string]any{"formatVersion": 1, "flags": tc.flags})).Bundle.Scope
			if !reflect.DeepEqual(s.NoEndpoints, tc.want) {
				t.Errorf("noEndpoints = %v, want %v", deref(s.NoEndpoints), deref(tc.want))
			}
			wantUnknown := tc.want == nil
			if got := hasUnknown(s, fieldNoEndpoints); got != wantUnknown {
				t.Errorf("noEndpoints unknown = %v, want %v (%v)", got, wantUnknown, s.Unknown)
			}
		})
	}
}

// TestHeaderMinimal covers the writer's minimal manifest: it keeps the
// build, times, flags, -n and install names, and drops the rest of the scope.
func TestHeaderMinimal(t *testing.T) {
	b := readManifest(t, map[string]any{
		"formatVersion": 1,
		"build":         map[string]any{"version": "v0.2.0", "commit": "abc", "date": "2026-11-30"},
		"flags":         []map[string]any{{"name": "all-controllers", "value": "true"}, {"name": "namespace"}},
		"scope": map[string]any{"namespace": "team-a", "installsOmitted": 2,
			"installs": []map[string]any{{"namespace": "kgateway-system", "deployment": "kgateway"}}},
		"start": captured, "sealed": captured, "end": captured.Add(time.Minute),
		"truncated": true, "itemsOmitted": 10,
	})
	want := Header{
		Format:   1,
		Producer: Producer{Version: "v0.2.0", Commit: "abc", Date: "2026-11-30"},
		Capture:  Capture{Start: captured, End: captured.Add(time.Minute)},
		Scope: Scope{Namespace: "team-a", AllControllers: ptr(true),
			Installs: []Install{{Namespace: "kgateway-system", Deployment: "kgateway"}}, InstallsOmitted: 2,
			Unknown: []string{fieldNoEndpoints, fieldWorkloadNamespaces, fieldOutsideBound}},
	}
	if got := New(b).Bundle; !reflect.DeepEqual(got, want) {
		t.Errorf("header:\n got %+v\nwant %+v", got, want)
	}
}

// TestHeaderPlaceholder covers the writer's placeholder manifest: only the
// format and times survive, so nothing else is shown as recorded.
func TestHeaderPlaceholder(t *testing.T) {
	b := readManifest(t, map[string]any{"formatVersion": 1, "start": captured, "sealed": captured, "end": captured,
		"finalization": "complete", "truncated": true, "memberLimit": map[string]any{"limit": 200000, "refused": 0}})
	want := Header{
		Format:  1,
		Capture: Capture{Start: captured, End: captured},
		Scope: Scope{Unknown: []string{fieldNamespace, fieldAllControllers, fieldNoEndpoints,
			fieldInstalls, fieldWorkloadNamespaces, fieldOutsideBound}},
		Unknown: []string{fieldProducer},
	}
	got := New(b).Bundle
	if !reflect.DeepEqual(got, want) {
		t.Errorf("header:\n got %+v\nwant %+v", got, want)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{`"producer":`, `"allControllers":`, `"noEndpoints":`, `"namespace":`} {
		if bytes.Contains(data, []byte(absent)) {
			t.Errorf("placeholder header shows %s: %s", absent, data)
		}
	}
}

// TestHeaderNoTimes names capture times the manifest lacks as unknown.
func TestHeaderNoTimes(t *testing.T) {
	h := New(readManifest(t, map[string]any{"formatVersion": 1, "build": map[string]any{"version": "v0.2.0"}})).Bundle
	if want := []string{fieldCaptureStart, fieldCaptureEnd}; !reflect.DeepEqual(h.Unknown, want) {
		t.Errorf("unknown = %v, want %v", h.Unknown, want)
	}
}

// TestHeaderClipped keeps cut lists with their omitted counts.
func TestHeaderClipped(t *testing.T) {
	b := readManifest(t, map[string]any{"formatVersion": 1, "scope": map[string]any{
		"workloadNamespaces": []string{"a"}, "workloadNamespacesOmitted": 3,
		"outsideBound": []string{"x"}, "outsideBoundOmitted": 4,
	}})
	s := New(b).Bundle.Scope
	if !reflect.DeepEqual(s.WorkloadNamespaces, []string{"a"}) || s.WorkloadNamespacesOmitted != 3 ||
		!reflect.DeepEqual(s.OutsideBound, []string{"x"}) || s.OutsideBoundOmitted != 4 || s.Unknown != nil {
		t.Errorf("scope = %+v", s)
	}
}

func deref(p *bool) any {
	if p == nil {
		return "unknown"
	}
	return *p
}

func hasUnknown(s Scope, field string) bool {
	for _, f := range s.Unknown {
		if f == field {
			return true
		}
	}
	return false
}
