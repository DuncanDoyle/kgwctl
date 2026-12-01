package collect_test

import (
	"context"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/collect"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// recordSink keeps Object writes by path and counts everything else.
type recordSink struct {
	mu       sync.Mutex
	objects  map[string]*unstructured.Unstructured
	errs     []error
	errPaths []string
	json     map[string][]byte
	text     map[string]string
	srcs     map[string]pb.Source
	omits    map[string]pb.OmitReason
	excluded map[schema.GroupKind]map[pb.ExcludeReason]int
}

func newRecordSink() *recordSink {
	return &recordSink{objects: map[string]*unstructured.Unstructured{}, srcs: map[string]pb.Source{},
		omits: map[string]pb.OmitReason{}, excluded: map[schema.GroupKind]map[pb.ExcludeReason]int{}}
}

func (s *recordSink) Object(_ context.Context, p pb.Path, u *unstructured.Unstructured, _ pb.Source) error {
	if err := pb.ValidatePath(p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[p.String()] = u.DeepCopy()
	return nil
}
func (s *recordSink) JSON(_ context.Context, a ib.JSONArtifact, p pb.Path, r io.Reader, src pb.Source) error {
	if a == ib.JSONConfigDump {
		return nil // config dumps are not recorded
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.json == nil {
		s.json = map[string][]byte{}
	}
	s.json[p.String()] = b
	s.srcs[p.String()] = src
	return nil
}
func (*recordSink) Prometheus(context.Context, pb.Path, io.Reader, pb.Source) error { return nil }
func (s *recordSink) Text(_ context.Context, p pb.Path, r io.Reader, src pb.Source) error {
	if err := pb.ValidatePath(p); err != nil {
		return err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.text == nil {
		s.text = map[string]string{}
	}
	s.text[p.String()] = string(b)
	s.srcs[p.String()] = src
	return nil
}
func (s *recordSink) Omit(p pb.Path, _ pb.Source, r pb.OmitReason) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.omits[p.String()] = r
	return nil
}
func (s *recordSink) Error(p pb.Path, _ pb.Source, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, err)
	s.errPaths = append(s.errPaths, p.String())
}
func (s *recordSink) Exclude(gk schema.GroupKind, r pb.ExcludeReason) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.excluded[gk] == nil {
		s.excluded[gk] = map[pb.ExcludeReason]int{}
	}
	s.excluded[gk][r]++
	return nil
}

// listItems returns the names in the List written at path.
func listItems(t *testing.T, s *recordSink, path string) []string {
	t.Helper()
	u, ok := s.objects[path]
	if !ok {
		t.Fatalf("no object at %s; have %v", path, keys(s.objects))
	}
	items, _, _ := unstructured.NestedSlice(u.Object, "items")
	var names []string
	for _, it := range items {
		names = append(names, (&unstructured.Unstructured{Object: it.(map[string]any)}).GetName())
	}
	return names
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func event(name string, fields map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"namespace": "team-a", "name": name}}}
	for k, v := range fields {
		u.Object[k] = v
	}
	return u
}

// TestEventsWindow: an Event counts by the latest of lastTimestamp, eventTime
// and series.lastObservedTime.
func TestEventsWindow(t *testing.T) {
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	old, recent := "2025-12-01T00:00:00Z", "2026-01-01T12:00:00.000000Z"
	dyn := workloadClient(
		namespace("team-a", nil),
		event("series", map[string]any{"lastTimestamp": old, "eventTime": old, "series": map[string]any{"lastObservedTime": recent}}),
		event("event-time", map[string]any{"lastTimestamp": old, "eventTime": recent}),
		event("last", map[string]any{"lastTimestamp": recent}),
		event("stale", map[string]any{"lastTimestamp": old, "eventTime": old, "series": map[string]any{"lastObservedTime": old}}),
	)
	env := pb.Env{Dynamic: dyn, Scope: pb.Scope{WorkloadNamespaces: []string{"team-a"}}, Window: pb.Window{Since: since}}
	s := newRecordSink()
	if err := collect.Workloads().Collect(context.Background(), env, s); err != nil {
		t.Fatal(err)
	}
	if len(s.errs) != 0 {
		t.Fatalf("errors: %v", s.errs)
	}
	got := map[string]bool{}
	for _, n := range listItems(t, s, "workloads/team-a/events.yaml") {
		got[n] = true
	}
	if !got["series"] || !got["event-time"] || !got["last"] || got["stale"] || len(got) != 3 {
		t.Errorf("events kept %v; want series, event-time and last", got)
	}
	if names := listItems(t, s, "workloads/team-a/pods.yaml"); len(names) != 0 {
		t.Errorf("pods %v, want an empty list", names)
	}
}

// workloadClient is a fake dynamic client that lists every workload kind and Namespaces.
func workloadClient(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "apps", Version: "v1", Resource: "deployments"}:                "DeploymentList",
		{Version: "v1", Resource: "pods"}:                                      "PodList",
		{Version: "v1", Resource: "services"}:                                  "ServiceList",
		{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}: "EndpointSliceList",
		{Version: "v1", Resource: "events"}:                                    "EventList",
		{Version: "v1", Resource: "namespaces"}:                                "NamespaceList",
	}, objs...)
}

func namespace(name string, labels map[string]any) *unstructured.Unstructured {
	md := map[string]any{"name": name, "uid": "u-" + name, "annotations": map[string]any{"owner": "kgwctl-canary-ns-annotation"}}
	if labels != nil {
		md["labels"] = labels
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": md,
		"spec": map[string]any{"finalizers": []any{"kubernetes"}}, "status": map[string]any{"phase": "Active"}}}
}

// TestWorkloadsNamespacesAndSlices: each collected namespace gets its name and
// labels only, EndpointSlices are listed like Services, and a namespace
// outside the bound gets skipped Service and EndpointSlice records, no request.
func TestWorkloadsNamespacesAndSlices(t *testing.T) {
	slice := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
		"metadata": map[string]any{"namespace": "team-a", "name": "svc-x1"}, "addressType": "IPv4"}}
	dyn := workloadClient(namespace("team-a", map[string]any{"tier": "web"}), namespace("kgateway-system", nil), namespace("team-c", nil), slice)
	env := pb.Env{Dynamic: dyn, Scope: pb.Scope{Namespace: "team-a", Installs: []pb.Install{{Namespace: "kgateway-system"}},
		WorkloadNamespaces: []string{"team-a"}, OutsideBound: []string{"team-c"}}}
	s := newRecordSink()
	if err := collect.Workloads().Collect(context.Background(), env, s); err != nil {
		t.Fatal(err)
	}
	if len(s.errs) != 0 {
		t.Fatalf("errors: %v at %v", s.errs, s.errPaths)
	}
	ns, ok := s.objects["workloads/team-a/namespace.yaml"]
	if !ok {
		t.Fatalf("no namespace record; have %v", keys(s.objects))
	}
	want := map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "team-a", "labels": map[string]any{"tier": "web"}}}
	if !reflect.DeepEqual(ns.Object, want) {
		t.Errorf("namespace record %v, want %v", ns.Object, want)
	}
	// The install namespace is in the -n bound, so resources are listed there.
	if _, ok := s.objects["workloads/kgateway-system/namespace.yaml"]; !ok {
		t.Errorf("no install namespace record; have %v", keys(s.objects))
	}
	if names := listItems(t, s, "workloads/team-a/endpointslices.yaml"); !slices.Equal(names, []string{"svc-x1"}) {
		t.Errorf("endpointslices %v, want svc-x1", names)
	}
	wantOmits := map[string]pb.OmitReason{"workloads/team-c/services.yaml": pb.OmitOutsideBound, "workloads/team-c/endpointslices.yaml": pb.OmitOutsideBound}
	if !maps.Equal(s.omits, wantOmits) {
		t.Errorf("omits %v, want %v", s.omits, wantOmits)
	}
	for _, a := range dyn.Actions() {
		g, _ := a.(interface{ GetName() string })
		if a.GetNamespace() == "team-c" || (g != nil && g.GetName() == "team-c") {
			t.Errorf("request for team-c: %v", a)
		}
	}
	for p := range s.objects {
		if strings.Contains(p, "team-c") {
			t.Errorf("object written outside the bound: %s", p)
		}
	}
}

// TestWorkloadsNamespacesAll: with all namespaces, every namespace gets its record.
func TestWorkloadsNamespacesAll(t *testing.T) {
	dyn := workloadClient(namespace("team-a", nil), namespace("team-b", map[string]any{"x": "y"}))
	s := newRecordSink()
	if err := collect.Workloads().Collect(context.Background(), pb.Env{Dynamic: dyn}, s); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"workloads/team-a/namespace.yaml", "workloads/team-b/namespace.yaml"} {
		if _, ok := s.objects[p]; !ok {
			t.Errorf("no %s; have %v", p, keys(s.objects))
		}
	}
	if len(s.errs) != 0 || len(s.omits) != 0 {
		t.Errorf("errors %v, omits %v", s.errs, s.omits)
	}
}
