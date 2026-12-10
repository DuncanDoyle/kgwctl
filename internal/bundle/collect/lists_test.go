package collect_test

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	discfake "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/collect"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// widgetDiscovery serves one namespaced custom kind in the kgateway
// category and the Gateway API's GatewayClasses.
func widgetDiscovery() *discfake.FakeDiscovery {
	verbs := []string{"get", "list", "watch"}
	f := &clienttesting.Fake{}
	f.Resources = []*metav1.APIResourceList{
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{
			{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: verbs, Categories: []string{"kgateway"}}}},
		{GroupVersion: "gateway.networking.k8s.io/v1", APIResources: []metav1.APIResource{
			{Name: "gatewayclasses", Kind: "GatewayClass", Verbs: verbs}}},
	}
	return &discfake.FakeDiscovery{Fake: f}
}

// observedClient is a dynamic client on srv through the guard and the
// observing transport, as the bundle command builds it.
func observedClient(t *testing.T, h http.HandlerFunc) dynamic.Interface {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d, err := dynamic.NewForConfig(ib.Observe(ib.Guard(&rest.Config{Host: srv.URL})))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// runRead runs cs in turn through the real writer and reads the archive
// back with kgwbundle.
func runRead(t *testing.T, env pb.Env, cs ...pb.Collector) *kgwbundle.Bundle {
	t.Helper()
	l, err := ib.DefaultLimits(ib.MinSize)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ib.NewSpool(t.TempDir(), l.RAM, l.MaxSize)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := ib.NewWriter(ib.Stdout(&buf), sp, "kgwctl-bundle-test", l, redact.Options{}, "", time.Now)
	if _, err := ib.Run(context.Background(), cs, env, w, ib.Manifest{}, ib.RunOptions{Workers: 1}); err != nil {
		t.Fatal(err)
	}
	b, err := kgwbundle.Read(bytes.NewReader(buf.Bytes()), kgwbundle.ReadOptions{MaxTotal: l.MaxSize})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// listOf returns the valid outcome of resource, the n-th one (from 0) when
// several collectors list it.
func listOf(t *testing.T, b *kgwbundle.Bundle, resource string, n int) kgwbundle.List {
	t.Helper()
	ls, ok := b.Lists()
	if !ok {
		t.Fatal("no list facts")
	}
	for _, l := range ls {
		if l.Outcome.Resource == resource {
			if n == 0 {
				return l
			}
			n--
		}
	}
	t.Fatalf("no valid %s outcome in %+v", resource, b.Manifest().Lists)
	return kgwbundle.List{}
}

const widgetsPath = "/apis/example.com/v1/widgets"

// TestListPagesOverHTTP: each page is checked against the request on its raw
// body before client-go's decoding is trusted; the transport tells a response
// without a body from a bad or cut one, and only the first allows a fallback.
func TestListPagesOverHTTP(t *testing.T) {
	widget := `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"w","namespace":"a","uid":"u-1"}}`
	list := func(kind, items string) string {
		return `{"apiVersion":"example.com/v1","kind":"` + kind + `","metadata":{},"items":` + items + `}`
	}
	type want struct {
		status       kgwbundle.ListStatus
		reason       kgwbundle.ListReason
		bodyReceived bool
		fallback     bool
		prove        kgwbundle.Reason
	}
	undecodable := want{status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonUndecodable, bodyReceived: true, prove: kgwbundle.ReasonListStatus}
	cases := []struct {
		name    string
		handler http.HandlerFunc
		timeout time.Duration
		want    want
	}{{
		name:    "a page with objects under a custom list kind",
		handler: body(list("WidgetCollection", "["+widget+"]")),
		want:    want{status: kgwbundle.ListComplete, bodyReceived: true},
	}, {
		name:    "an empty page under a custom list kind",
		handler: body(list("WidgetCollection", "[]")),
		want:    want{status: kgwbundle.ListComplete, bodyReceived: true, prove: kgwbundle.ReasonListEmpty},
	}, {
		name: "a 403 on the first page",
		handler: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"kind":"Status","code":403}`, http.StatusForbidden)
		},
		want: want{status: kgwbundle.ListDenied, reason: kgwbundle.ListReasonNoBody, fallback: true, prove: kgwbundle.ReasonListStatus},
	}, {
		name: "a request timeout before any body byte",
		// The handler never answers, so the request timeout always ends the request.
		handler: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		timeout: 100 * time.Millisecond,
		want:    want{status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonNoBody, fallback: true, prove: kgwbundle.ReasonListStatus},
	}, {
		name:    "a 200 that sends part of the first page and then fails",
		handler: partial(list("WidgetList", "["+widget)),
		want:    want{status: kgwbundle.ListFailed, bodyReceived: true, prove: kgwbundle.ReasonListStatus},
	}, {
		name:    "a single object",
		handler: body(widget),
		want:    undecodable,
	}, {
		name:    "a whole body that client-go cannot decode",
		handler: body(`{"apiVersion":`),
		want:    undecodable,
	}, {
		name:    "items missing",
		handler: body(`{"apiVersion":"example.com/v1","kind":"WidgetList","metadata":{}}`),
		want:    undecodable,
	}, {
		name:    "items null",
		handler: body(list("WidgetList", "null")),
		want:    undecodable,
	}, {
		name:    "an empty page with a non-string continue",
		handler: body(`{"apiVersion":"example.com/v1","kind":"WidgetList","metadata":{"continue":5},"items":[]}`),
		want:    undecodable,
	}, {
		name:    "a valid items array under the wrong apiVersion",
		handler: body(`{"apiVersion":"example.com/v2","kind":"WidgetList","metadata":{},"items":[]}`),
		want:    undecodable,
	}, {
		name:    "a single custom resource carrying items",
		handler: body(`{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"w"},"items":[]}`),
		want:    undecodable,
	}, {
		name:    "items that name another kind",
		handler: body(list("WidgetList", `[{"apiVersion":"example.com/v1","kind":"Gadget","metadata":{"name":"g","namespace":"a","uid":"u-2"}}]`)),
		want:    undecodable,
	}, {
		name: "a failure after one page",
		handler: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("continue") == "" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"apiVersion":"example.com/v1","kind":"WidgetList","metadata":{"continue":"c1"},"items":[` + widget + `]}`))
				return
			}
			http.Error(w, "boom", http.StatusInternalServerError)
		},
		want: want{status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonErrorAfterPage, bodyReceived: true, prove: kgwbundle.ReasonListStatus},
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dyn := observedClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != widgetsPath {
					http.NotFound(w, r)
					return
				}
				tc.handler(w, r)
			})
			timeout := cmp.Or(tc.timeout, 5*time.Second)
			b := runRead(t, pb.Env{Dynamic: dyn, Discovery: widgetDiscovery(), RequestTimeout: timeout}, collect.Resources(nil))
			l := listOf(t, b, "widgets", 0)
			o := l.Outcome
			got := want{status: o.Status, reason: o.Reason, bodyReceived: o.BodyReceived != nil && *o.BodyReceived, fallback: l.Fallback}
			if _, got.prove = b.ProveList(o.ID); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
			if o.BodyReceived == nil {
				t.Error("bodyReceived not recorded")
			}
			if o.Status != kgwbundle.ListComplete && len(l.Members) != 0 {
				t.Errorf("members written: %v", l.Members)
			}
		})
	}
}

// TestGatewayClassesTwoReads: both collectors list GatewayClasses. The
// resources list gets no body and the install list loses a partial body; only
// the first allows a fallback, through its own linked error record.
func TestGatewayClassesTwoReads(t *testing.T) {
	var mu sync.Mutex
	n := 0
	dyn := observedClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/gateway.networking.k8s.io/v1/gatewayclasses" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		partial(`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClassList","items":[{"apiVersion"`)(w, r)
	})
	b := runRead(t, pb.Env{Dynamic: dyn, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second}, collect.Resources(nil), collect.Install())
	res, inst := listOf(t, b, "gatewayclasses", 0), listOf(t, b, "gatewayclasses", 1)
	if res.Outcome.Status != kgwbundle.ListDenied || !res.Fallback {
		t.Errorf("resources outcome %+v, fallback %v", res.Outcome, res.Fallback)
	}
	if inst.Outcome.Status != kgwbundle.ListFailed || !*inst.Outcome.BodyReceived || inst.Fallback {
		t.Errorf("install outcome %+v, fallback %v", inst.Outcome, inst.Fallback)
	}
	for _, tc := range []struct {
		path string
		id   string
	}{{"resources/gateway.networking.k8s.io/GatewayClass", res.Outcome.ID}, {"install/_cluster", inst.Outcome.ID}} {
		rs := b.Records(tc.path)
		if len(rs) != 1 || rs[0].List != tc.id || rs[0].Status == kgwbundle.ItemOK {
			t.Errorf("%s records %+v, want one error naming %s", tc.path, rs, tc.id)
		}
	}
}

// body answers with s.
func body(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(s))
	}
}

// partial sends a 200 that promises more than s and then closes the
// connection, so the client reads part of the body and then fails.
func partial(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: " +
			strings.Repeat("9", 4) + "\r\n\r\n" + s)
		_ = rw.Flush()
	}
}

// fullClient is a fake dynamic client over every kind the built-in
// collectors list.
func fullClient(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "apps", Version: "v1", Resource: "deployments"}:                               "DeploymentList",
		{Version: "v1", Resource: "pods"}:                                                     "PodList",
		{Version: "v1", Resource: "services"}:                                                 "ServiceList",
		{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}:                "EndpointSliceList",
		{Version: "v1", Resource: "events"}:                                                   "EventList",
		{Version: "v1", Resource: "namespaces"}:                                               "NamespaceList",
		{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}:           "HTTPRouteList",
		{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}:       "GatewayClassList",
		{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}: "CustomResourceDefinitionList",
	}, objs...)
}

func withUID(u *unstructured.Unstructured) *unstructured.Unstructured {
	u.SetUID(types.UID("u-" + u.GetNamespace() + "-" + u.GetKind() + "-" + u.GetName()))
	return u
}

// TestCollectorListsProven runs the list collectors over a fake cluster:
// every population they write is proven by the reader, with the status the
// writer rules give, and every listed item names its list (§14.3).
func TestCollectorListsProven(t *testing.T) {
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	event := func(name, at string) *unstructured.Unstructured {
		return withUID(&unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Event",
			"metadata": map[string]any{"namespace": "a", "name": name}, "lastTimestamp": at}})
	}
	crd := func(name, group string) *unstructured.Unstructured {
		return withUID(&unstructured.Unstructured{Object: map[string]any{"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
			"metadata": map[string]any{"name": name}, "spec": map[string]any{"group": group, "versions": []any{map[string]any{"name": "v1", "served": true}}}}})
	}
	objs := []runtime.Object{
		withUID(namespace("a", map[string]any{"tier": "web"})), withUID(namespace("b", nil)),
		withUID(obj("v1", "Pod", "a", "p")), withUID(obj("v1", "Pod", "b", "p")),
		event("recent", "2026-01-01T12:00:00Z"), event("stale", "2025-12-01T00:00:00Z"),
		withUID(obj("gateway.networking.k8s.io/v1", "HTTPRoute", "a", "kept")),
		withUID(obj("gateway.networking.k8s.io/v1", "HTTPRoute", "b", "foreign")),
		withUID(obj("gateway.networking.k8s.io/v1", "GatewayClass", "", "gc")),
		crd("httproutes.gateway.networking.k8s.io", "gateway.networking.k8s.io"), crd("widgets.example.com", "example.com"),
	}
	keep := func(u *unstructured.Unstructured) pb.ExcludeReason {
		if u.GetName() == "foreign" {
			return pb.ExcludeOwnership
		}
		return pb.ExcludeNone
	}
	verbs := []string{"get", "list", "watch"}
	f := &clienttesting.Fake{}
	f.Resources = []*metav1.APIResourceList{{GroupVersion: "gateway.networking.k8s.io/v1", APIResources: []metav1.APIResource{
		{Name: "httproutes", Kind: "HTTPRoute", Namespaced: true, Verbs: verbs}, {Name: "gatewayclasses", Kind: "GatewayClass", Verbs: verbs}}}}
	type want struct {
		status kgwbundle.ListStatus
		domain kgwbundle.ListDomain
	}
	all := map[string][]want{
		"deployments":               {{kgwbundle.ListComplete, kgwbundle.DomainAllNamespaces}},
		"pods":                      {{kgwbundle.ListComplete, kgwbundle.DomainAllNamespaces}},
		"services":                  {{kgwbundle.ListComplete, kgwbundle.DomainAllNamespaces}},
		"endpointslices":            {{kgwbundle.ListComplete, kgwbundle.DomainAllNamespaces}},
		"events":                    {{kgwbundle.ListFiltered, kgwbundle.DomainAllNamespaces}},
		"namespaces":                {{kgwbundle.ListComplete, kgwbundle.DomainCluster}},
		"httproutes":                {{kgwbundle.ListFiltered, kgwbundle.DomainAllNamespaces}},
		"gatewayclasses":            {{kgwbundle.ListComplete, kgwbundle.DomainCluster}, {kgwbundle.ListComplete, kgwbundle.DomainCluster}},
		"customresourcedefinitions": {{kgwbundle.ListFiltered, kgwbundle.DomainCluster}},
	}
	bound := map[string][]want{
		"deployments":               {{kgwbundle.ListComplete, kgwbundle.DomainNamespace}},
		"pods":                      {{kgwbundle.ListComplete, kgwbundle.DomainNamespace}},
		"services":                  {{kgwbundle.ListComplete, kgwbundle.DomainNamespace}},
		"endpointslices":            {{kgwbundle.ListComplete, kgwbundle.DomainNamespace}},
		"events":                    {{kgwbundle.ListFiltered, kgwbundle.DomainNamespace}},
		"httproutes":                {{kgwbundle.ListComplete, kgwbundle.DomainNamespace}},
		"gatewayclasses":            {{kgwbundle.ListComplete, kgwbundle.DomainCluster}, {kgwbundle.ListComplete, kgwbundle.DomainCluster}},
		"customresourcedefinitions": {{kgwbundle.ListFiltered, kgwbundle.DomainCluster}},
	}
	for _, tc := range []struct {
		name  string
		scope pb.Scope
		want  map[string][]want
	}{
		{"all namespaces", pb.Scope{}, all},
		{"bound to one namespace", pb.Scope{Namespace: "a", WorkloadNamespaces: []string{"a"}}, bound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := pb.Env{Dynamic: answeredDynamic(t, fullClient(objs...)), Discovery: &discfake.FakeDiscovery{Fake: f}, Scope: tc.scope, Keep: keep,
				Window: pb.Window{Since: since}, RequestTimeout: 5 * time.Second}
			b := runRead(t, env, collect.Resources(nil), collect.Workloads(), collect.Install(), collect.API())
			ls, _ := b.Lists()
			got := map[string][]want{}
			for _, l := range ls {
				o := l.Outcome
				got[o.Resource] = append(got[o.Resource], want{o.Status, o.Domain})
				if _, r := b.ProveList(o.ID); r != "" {
					t.Errorf("%s (%s) not proven: %s; outcome %+v, members %v", o.ID, o.Resource, r, o, l.Members)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("outcomes %v, want %v", got, tc.want)
			}
			for _, it := range b.Manifest().Items {
				listed := strings.HasPrefix(it.Path, "resources/") || strings.HasPrefix(it.Path, "install/_cluster/") ||
					strings.HasPrefix(it.Path, "workloads/") && (tc.scope.Namespace == "" || !strings.HasSuffix(it.Path, pb.NamespaceFile)) ||
					it.Path == "cluster/crds.json"
				if rs := b.Records(it.Path); listed != (rs[0].Membership == kgwbundle.MembershipList) {
					t.Errorf("%s membership %s", it.Path, rs[0].Membership)
				}
				// served.json reads the fake discovery, which no transport answers, so its window is unknown.
				if !listed {
					_, ok := b.ReadWindow(it.Path)
					if want := it.Path != "cluster/"+pb.VersionFile && it.Path != "cluster/"+pb.ServedFile; ok != want {
						t.Errorf("%s has a read window: %v, want %v", it.Path, ok, want)
					}
				}
			}
		})
	}
}

// answeredDynamic wraps d so that each List and Get first sends a request
// with its context through the Observe transport to a fake server that
// answers, so the fake client's reads have windows, as a real client's do.
func answeredDynamic(t *testing.T, d dynamic.Interface) dynamic.Interface {
	t.Helper()
	rt, err := rest.HTTPWrappersForConfig(ib.Observe(&rest.Config{}), answeringTransport{})
	if err != nil {
		t.Fatal(err)
	}
	return answeredClient{Interface: d, rt: rt}
}

// answeringTransport reports a request write and a response, then answers
// 304 with one byte: not a 2xx, so a page's checks still read the fake list.
type answeringTransport struct{}

func (answeringTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
		if trace.WroteRequest != nil {
			trace.WroteRequest(httptrace.WroteRequestInfo{})
		}
		if trace.GotFirstResponseByte != nil {
			trace.GotFirstResponseByte()
		}
	}
	return &http.Response{StatusCode: http.StatusNotModified, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("x")), Request: req}, nil
}

// exchange sends one answered request with ctx through rt.
func exchange(ctx context.Context, rt http.RoundTripper) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fake/", nil)
	if err != nil {
		return
	}
	if resp, err := rt.RoundTrip(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

type answeredClient struct {
	dynamic.Interface
	rt http.RoundTripper
}

func (c answeredClient) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	return answeredResource{NamespaceableResourceInterface: c.Interface.Resource(gvr), rt: c.rt}
}

type answeredResource struct {
	dynamic.NamespaceableResourceInterface
	rt http.RoundTripper
}

func (r answeredResource) Namespace(ns string) dynamic.ResourceInterface {
	return answeredNamespace{ResourceInterface: r.NamespaceableResourceInterface.Namespace(ns), rt: r.rt}
}

func (r answeredResource) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	exchange(ctx, r.rt)
	return r.NamespaceableResourceInterface.List(ctx, opts)
}

func (r answeredResource) Get(ctx context.Context, name string, opts metav1.GetOptions, sub ...string) (*unstructured.Unstructured, error) {
	exchange(ctx, r.rt)
	return r.NamespaceableResourceInterface.Get(ctx, name, opts, sub...)
}

type answeredNamespace struct {
	dynamic.ResourceInterface
	rt http.RoundTripper
}

func (r answeredNamespace) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	exchange(ctx, r.rt)
	return r.ResourceInterface.List(ctx, opts)
}

func (r answeredNamespace) Get(ctx context.Context, name string, opts metav1.GetOptions, sub ...string) (*unstructured.Unstructured, error) {
	exchange(ctx, r.rt)
	return r.ResourceInterface.Get(ctx, name, opts, sub...)
}
