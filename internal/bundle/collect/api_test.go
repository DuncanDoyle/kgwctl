package collect_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/collect"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

var crdGVR = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

// discoveryServer serves legacy discovery: core v1, two Gateway API versions,
// and with failGV metrics.k8s.io/v1beta1 answering 503. With down, every request fails.
func discoveryServer(t *testing.T, down, failGV bool) discovery.DiscoveryInterface {
	t.Helper()
	groups := `{"name":"gateway.networking.k8s.io","versions":[{"groupVersion":"gateway.networking.k8s.io/v1","version":"v1"},
			{"groupVersion":"gateway.networking.k8s.io/v1beta1","version":"v1beta1"}],
			"preferredVersion":{"groupVersion":"gateway.networking.k8s.io/v1","version":"v1"}}`
	if failGV {
		groups += `,{"name":"metrics.k8s.io","versions":[{"groupVersion":"metrics.k8s.io/v1beta1","version":"v1beta1"}],
			"preferredVersion":{"groupVersion":"metrics.k8s.io/v1beta1","version":"v1beta1"}}`
	}
	docs := map[string]string{
		"/api":  `{"kind":"APIVersions","versions":["v1"]}`,
		"/apis": `{"kind":"APIGroupList","groups":[` + groups + `]}`,
		"/api/v1": `{"kind":"APIResourceList","groupVersion":"v1","resources":[
			{"name":"pods","kind":"Pod","namespaced":true,"verbs":["list"]},
			{"name":"pods/log","kind":"Pod","namespaced":true,"verbs":["get"]},
			{"name":"namespaces","kind":"Namespace","namespaced":false,"verbs":["list"]}]}`,
		"/apis/gateway.networking.k8s.io/v1": `{"kind":"APIResourceList","groupVersion":"gateway.networking.k8s.io/v1","resources":[
			{"name":"gateways","kind":"Gateway","namespaced":true,"verbs":["list"]},
			{"name":"gateways/status","kind":"Gateway","namespaced":true,"verbs":["get"]},
			{"name":"gatewayclasses","kind":"GatewayClass","namespaced":false,"verbs":["list"]}]}`,
		"/apis/gateway.networking.k8s.io/v1beta1": `{"kind":"APIResourceList","groupVersion":"gateway.networking.k8s.io/v1beta1","resources":[
			{"name":"referencegrants","kind":"ReferenceGrant","namespaced":true,"verbs":["list"]}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		doc, ok := docs[r.URL.Path]
		if down || r.URL.Path == "/apis/metrics.k8s.io/v1beta1" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, doc)
	}))
	t.Cleanup(srv.Close)
	disc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return disc
}

// crd returns a CRD of group with versions name:served and annotations, plus
// a schema that crds.json must not carry.
func crd(name, group string, versions map[string]bool, ann map[string]string) *unstructured.Unstructured {
	var vs []any
	for _, v := range []string{"v1", "v1beta1", "v1alpha2", "v1alpha1"} {
		if served, ok := versions[v]; ok {
			vs = append(vs, map[string]any{"name": v, "served": served, "storage": v == "v1",
				"schema": map[string]any{"openAPIV3Schema": map[string]any{"description": "schema-canary"}}})
		}
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"group": group, "versions": vs},
	}}
	if ann != nil {
		u.SetAnnotations(ann)
	}
	return u
}

func crdClient(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{crdGVR: "CustomResourceDefinitionList"}, objs...)
}

func apiEnv(disc discovery.DiscoveryInterface, dyn *dynfake.FakeDynamicClient) pb.Env {
	return pb.Env{Discovery: disc, Dynamic: dyn, RequestTimeout: 5 * time.Second}
}

// TestAPIServed: served.json lists every served resource of every group
// version, subresources left out, sorted, and the group version that failed
// discovery as a failure (design §5.1).
func TestAPIServed(t *testing.T) {
	s := newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, false, true), crdClient()), s); err != nil {
		t.Fatal(err)
	}
	b, ok := s.json["cluster/served.json"]
	if !ok {
		t.Fatalf("no cluster/served.json; errors %v at %v", s.errs, s.errPaths)
	}
	var got kgwbundle.Served
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := kgwbundle.Served{
		Resources: []kgwbundle.ServedResource{
			{Group: "", Version: "v1", Resource: "namespaces", Kind: "Namespace", Namespaced: false},
			{Group: "", Version: "v1", Resource: "pods", Kind: "Pod", Namespaced: true},
			{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses", Kind: "GatewayClass", Namespaced: false},
			{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways", Kind: "Gateway", Namespaced: true},
			{Group: "gateway.networking.k8s.io", Version: "v1beta1", Resource: "referencegrants", Kind: "ReferenceGrant", Namespaced: true},
		},
		Failures: []kgwbundle.DiscoveryFailure{
			{Group: "metrics.k8s.io", Version: "v1beta1", Status: kgwbundle.ItemFailed, Reason: "503 Service Unavailable (ServiceUnavailable)"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("served.json\n got %+v\nwant %+v", got, want)
	}
	if !strings.Contains(string(b), `"namespaced":false`) || !strings.Contains(string(b), `"group":""`) {
		t.Errorf("served.json drops a zero field: %s", b)
	}
	if s.srcs["cluster/served.json"].Operation != pb.OpList {
		t.Errorf("served.json source %+v, want operation list", s.srcs["cluster/served.json"])
	}
}

// TestAPICRDs: crds.json holds the Gateway API CRDs only, with served
// versions and the two bundle annotations; no schema reaches it. An
// annotation over the cap is named in clippedAnnotations, not just left out.
func TestAPICRDs(t *testing.T) {
	ann := map[string]string{"gateway.networking.k8s.io/bundle-version": "v1.7.0",
		"gateway.networking.k8s.io/channel": "standard", "other": "dropped-canary"}
	long := map[string]string{"gateway.networking.k8s.io/bundle-version": "v" + strings.Repeat("9", 300) + "-long-canary",
		"gateway.networking.k8s.io/channel": "experimental"}
	dyn := crdClient(
		crd("gateways.gateway.networking.k8s.io", "gateway.networking.k8s.io", map[string]bool{"v1": true, "v1beta1": true, "v1alpha2": false}, ann),
		crd("xlistenersets.gateway.networking.x-k8s.io", "gateway.networking.x-k8s.io", map[string]bool{"v1alpha1": true}, long),
		crd("trafficpolicies.gateway.kgateway.dev", "gateway.kgateway.dev", map[string]bool{"v1": true}, nil),
	)
	s := newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, false, true), dyn), s); err != nil {
		t.Fatal(err)
	}
	b, ok := s.json["cluster/crds.json"]
	if !ok {
		t.Fatalf("no cluster/crds.json; errors %v at %v", s.errs, s.errPaths)
	}
	var got kgwbundle.CRDs
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := kgwbundle.CRDs{CRDs: []kgwbundle.CRD{
		{Name: "gateways.gateway.networking.k8s.io", ServedVersions: []string{"v1", "v1beta1"}, BundleVersion: "v1.7.0", Channel: "standard"},
		{Name: "xlistenersets.gateway.networking.x-k8s.io", ServedVersions: []string{"v1alpha1"}, Channel: "experimental",
			ClippedAnnotations: []string{kgwbundle.BundleVersionAnnotation}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("crds.json\n got %+v\nwant %+v", got, want)
	}
	for _, canary := range []string{"schema-canary", "dropped-canary", "kgateway.dev", "long-canary"} {
		if strings.Contains(string(b), canary) {
			t.Errorf("crds.json holds %q: %s", canary, b)
		}
	}
}

// TestAPICRDsEmpty: no Gateway API CRD is an empty list, not a missing file.
func TestAPICRDsEmpty(t *testing.T) {
	s := newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, false, true), crdClient()), s); err != nil {
		t.Fatal(err)
	}
	if b := string(s.json["cluster/crds.json"]); b != `{"crds":[]}` {
		t.Errorf("crds.json = %q, want an empty list", b)
	}
}

// TestAPIReadsFail: a denied CRD list is a denied item at cluster/crds.json,
// never an empty file; served.json is still written. With discovery down too,
// the collector fails, so an unreachable cluster never counts as cluster data.
func TestAPIReadsFail(t *testing.T) {
	denied := func() *dynfake.FakeDynamicClient {
		dyn := crdClient()
		dyn.PrependReactor("list", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(crdGVR.GroupResource(), "", fmt.Errorf("denied"))
		})
		return dyn
	}

	s := newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, false, false), denied()), s); err != nil {
		t.Fatalf("crds denied: %v", err)
	}
	if _, ok := s.json["cluster/crds.json"]; ok {
		t.Error("crds denied: crds.json written")
	}
	if _, ok := s.json["cluster/served.json"]; !ok {
		t.Error("crds denied: served.json missing")
	}
	if len(s.errs) != 1 || s.errPaths[0] != "cluster/crds.json" || !apierrors.IsForbidden(s.errs[0]) {
		t.Errorf("crds denied: errors %v at %v, want one forbidden at cluster/crds.json", s.errs, s.errPaths)
	}

	s = newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, true, true), crdClient()), s); err != nil {
		t.Fatalf("discovery down: %v", err)
	}
	if _, ok := s.json["cluster/served.json"]; ok {
		t.Error("discovery down: served.json written")
	}
	if len(s.errPaths) != 1 || s.errPaths[0] != "cluster/served.json" {
		t.Errorf("discovery down: errors %v at %v, want one at cluster/served.json", s.errs, s.errPaths)
	}

	s = newRecordSink()
	if err := collect.API().Collect(context.Background(), apiEnv(discoveryServer(t, true, true), denied()), s); err == nil {
		t.Error("both reads failed: collector did not fail")
	}
	if len(s.json) != 0 || len(s.errPaths) != 2 {
		t.Errorf("both reads failed: json %v, errors %v at %v", s.json, s.errs, s.errPaths)
	}
}

// TestAPIPartialDiscoveryInManifest: through the real writer, a group version
// that failed discovery makes the api collector partial with a failed cluster/
// item, so the gap shows in the manifest even without the resources collector.
func TestAPIPartialDiscoveryInManifest(t *testing.T) {
	for _, failGV := range []bool{false, true} {
		r := newLogsRun(t)
		m, err := ib.Run(context.Background(), []pb.Collector{collect.API()}, apiEnv(discoveryServer(t, false, failGV), crdClient()),
			r.w, ib.Manifest{}, ib.RunOptions{})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want, wantItem := pb.CollectorOK, pb.ItemStatus("")
		if failGV {
			want, wantItem = pb.CollectorPartial, pb.ItemFailed
		}
		if len(m.Collectors) != 1 || m.Collectors[0].Status != want {
			t.Errorf("failGV %t: collectors %+v, want api %s", failGV, m.Collectors, want)
		}
		var got pb.ItemStatus
		var reason string
		for _, it := range m.Items {
			switch it.Path {
			case "cluster":
				got, reason = it.Status, it.Reason
			case "cluster/served.json":
				if it.Status != pb.ItemOK {
					t.Errorf("failGV %t: served.json %s", failGV, it.Status)
				}
			}
		}
		if got != wantItem || (failGV && !strings.Contains(reason, "discovery incomplete")) {
			t.Errorf("failGV %t: cluster item %q (%q), want %q", failGV, got, reason, wantItem)
		}
	}
}
