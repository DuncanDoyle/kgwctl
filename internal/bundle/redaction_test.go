package bundle

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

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
