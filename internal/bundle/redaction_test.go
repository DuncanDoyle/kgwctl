package bundle

import (
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// TestWriterCredentialBooleans writes objects through the writer and decodes the
// members: booleans under credential-named keys keep their value (O7), while a
// numeric password and a boolean in a sensitive header pair stay masked.
func TestWriterCredentialBooleans(t *testing.T) {
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	s := h.w.Sink("workloads")
	dep := pb.Path{pb.WorkloadsDir, "ns", "Deployment", "kgw.yaml"}
	sa := pb.Path{pb.WorkloadsDir, "ns", "ServiceAccount", "kgw.yaml"}
	cr := pb.Path{pb.ResourcesDir, "example.com", "Widget", "ns", "w.yaml"}
	for _, o := range []struct {
		p pb.Path
		y string
	}{
		{dep, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: kgw, namespace: ns}
spec:
  selector: {matchLabels: {app: kgw}}
  template:
    metadata: {labels: {app: kgw}}
    spec:
      automountServiceAccountToken: false
      containers: [{name: c, image: img}]
`},
		{sa, `
apiVersion: v1
kind: ServiceAccount
metadata: {name: kgw, namespace: ns}
automountServiceAccountToken: false
`},
		{cr, `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: ns}
spec:
  password: 123456
  headers: [{name: x-api-key, value: true}]
`},
	} {
		if err := s.Object(bg, o.p, objectFromYAML(t, []byte(o.y)), pb.Source{}); err != nil {
			t.Fatalf("%s: %v", o.p, err)
		}
	}
	h.w.Seal()
	a := h.finish(t, Manifest{}, "workloads")

	member := func(p pb.Path) []byte {
		t.Helper()
		b, ok := a.File(p.String())
		if !ok {
			t.Fatalf("%s missing", p)
		}
		return b
	}
	var d appsv1.Deployment
	if err := yaml.UnmarshalStrict(member(dep), &d); err != nil {
		t.Fatalf("Deployment does not decode: %v", err)
	}
	if v := d.Spec.Template.Spec.AutomountServiceAccountToken; v == nil || *v {
		t.Errorf("Deployment automountServiceAccountToken = %v, want false", v)
	}
	var acct corev1.ServiceAccount
	if err := yaml.UnmarshalStrict(member(sa), &acct); err != nil {
		t.Fatalf("ServiceAccount does not decode: %v", err)
	}
	if v := acct.AutomountServiceAccountToken; v == nil || *v {
		t.Errorf("ServiceAccount automountServiceAccountToken = %v, want false", v)
	}

	var w unstructured.Unstructured
	if err := yaml.Unmarshal(member(cr), &w.Object); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := unstructured.NestedFieldNoCopy(w.Object, "spec", "password"); v != redact.Marker {
		t.Errorf("spec.password = %v, want masked", v)
	}
	hs, _, _ := unstructured.NestedSlice(w.Object, "spec", "headers")
	if len(hs) != 1 || hs[0].(map[string]any)["value"] != redact.Marker {
		t.Errorf("header pair = %v, want its boolean masked", hs)
	}
}

// TestWriterLabelsMarked checks the labels-marked guarantee: the key-name,
// header-pair and pattern rules leave the marker in a metadata.labels value,
// every other value is unchanged, and no rule removes a label key.
func TestWriterLabelsMarked(t *testing.T) {
	labels := map[string]string{
		"api-token":                  "abc",                  // key-name rule
		"name":                       "authorization",        // makes "value" a header pair
		"value":                      "xyz",                  // header-pair rule
		"aws":                        "AKIAABCDEFGHIJKLMNOP", // pattern rule
		"kubernetes.io/service-name": "web",
		"managedFields":              "kept",
		"kubectl.kubernetes.io/last-applied-configuration": "kept",
	}
	rewritten := map[string]bool{"api-token": true, "value": true, "aws": true}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Namespace",
		"metadata": map[string]any{"name": "team-a", "labels": toAny(labels)},
	}}
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	p := pb.Path{pb.WorkloadsDir, "team-a", "Namespace", "team-a.yaml"}
	if err := h.w.Sink("workloads").Object(bg, p, u, pb.Source{}); err != nil {
		t.Fatal(err)
	}
	h.w.Seal()
	if err := h.w.Finalize([]string{"workloads"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)
	if !b.Guaranteed(kgwbundle.GuaranteeLabelsMarked) {
		t.Errorf("guarantees %v, want %s", b.Manifest().Guarantees, kgwbundle.GuaranteeLabelsMarked)
	}
	_, data, ok := b.Committed(p.String())
	if !ok {
		t.Fatalf("%s not committed", p)
	}
	var ns corev1.Namespace
	if err := yaml.UnmarshalStrict(data, &ns); err != nil {
		t.Fatal(err)
	}
	if len(ns.Labels) != len(labels) {
		t.Errorf("labels %v, want keys of %v", ns.Labels, labels)
	}
	for k, v := range labels {
		got, ok := ns.Labels[k]
		switch {
		case !ok:
			t.Errorf("label key %q removed", k)
		case rewritten[k] != kgwbundle.LabelRewritten(got):
			t.Errorf("label %q = %q, rewritten %v", k, got, rewritten[k])
		case !rewritten[k] && got != v:
			t.Errorf("label %q = %q, want %q", k, got, v)
		}
	}
}

func toAny(m map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// TestWriterSelectorsWhole checks that a discovery scope is usable only as a
// whole: an omitted, clipped, marked or "<error>" selector makes it unusable.
func TestWriterSelectorsWhole(t *testing.T) {
	long := "team=" + strings.Repeat("a", 300)
	scopes := []struct {
		name    string
		d       pb.DiscoveryScope
		whole   bool
		clipped int
	}{
		{"match-all", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"<none>"}}, true, 0},
		{"plain", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"team=a", "env in (prod)"}}, true, 0},
		{"clipped", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"team=a", long, long}}, false, 2},
		{"omitted", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"team=a"}, SelectorsOmitted: 1}, false, 0},
		{"marked", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"key=AKIAABCDEFGHIJKLMNOP"}}, false, 0},
		{"error", pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"<error>"}}, false, 0},
	}
	var m Manifest
	for _, s := range scopes {
		m.Scope.Installs = append(m.Scope.Installs, pb.Install{Namespace: "kgw", Deployment: s.name, Discovery: s.d})
	}
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	h.w.Seal()
	if err := h.w.Finalize(nil, m); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)
	got := b.Manifest().Scope.Installs
	if len(got) != len(scopes) {
		t.Fatalf("%d installs, want %d", len(got), len(scopes))
	}
	for i, s := range scopes {
		d := got[i].Discovery
		if d.SelectorsClipped != s.clipped || b.SelectorsWhole(d) != s.whole {
			t.Errorf("%s: clipped %d whole %v, want %d and %v (%+v)", s.name, d.SelectorsClipped, b.SelectorsWhole(d), s.clipped, s.whole, d)
		}
		for _, sel := range d.Selectors {
			if len(sel) > maxString {
				t.Errorf("%s: selector of %d bytes", s.name, len(sel))
			}
		}
	}
}

// TestGuaranteesSurviveBounding checks that the minimal and placeholder
// manifests keep the guarantees, so a cut manifest still states them.
func TestGuaranteesSurviveBounding(t *testing.T) {
	m := unboundable()
	m.Guarantees = []string{kgwbundle.GuaranteeLabelsMarked}
	Bound(&m, 4096)
	if !m.Truncated {
		t.Fatal("expected minimal manifest")
	}
	for name, got := range map[string]Manifest{"minimal": m, "placeholder": placeholder(m)} {
		if w := toWire(got); !slices.Equal(w.Guarantees, []string{kgwbundle.GuaranteeLabelsMarked}) {
			t.Errorf("%s guarantees %v", name, w.Guarantees)
		}
	}
}
