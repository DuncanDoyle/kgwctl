package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/app"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// conformanceDirEnv names the directory TestConformanceFixtures writes the
// kgwbundle conformance archives to; unset, the test is skipped.
const conformanceDirEnv = "KGWBUNDLE_CONFORMANCE_DIR"

// Config dump sections for the conformance fixtures.
const (
	listenerType = `"@type":"type.googleapis.com/envoy.config.listener.v3.Listener"`
	activeState  = `"active_state":{"version_info":"v1","listener":{` + listenerType + `,"name":"listener~8080",` +
		`"address":{"socket_address":{"address":"0.0.0.0","port_value":8080}}},"last_updated":"2026-01-02T03:04:00Z"}`
	errorState = `"error_state":{"failed_configuration":{` + listenerType + `,"name":"listener~8080"},` +
		`"last_update_attempt":"2026-01-02T03:04:01Z","details":"error adding listener '0.0.0.0:8080': duplicate filter chain match"}`
	// activeListener, errorListener and rejectedListener are dynamic listener entries.
	activeListener   = `{"name":"listener~8080",` + activeState + `}`
	errorListener    = `{"name":"listener~8080",` + activeState + `,` + errorState + `}`
	rejectedListener = `{"name":"listener~8080",` + errorState + `}`
	// malformedListener has a number where the listener name is a string.
	malformedListener = `{"name":"listener~9090","active_state":{"listener":{` + listenerType + `,"name":9090}}}`
	staticListener    = `{"listener":{` + listenerType + `,"name":"admin","address":{"socket_address":{"address":"127.0.0.1","port_value":19000}}},"last_updated":"2026-01-02T03:00:00Z"}`
	routesSection     = `{"@type":"type.googleapis.com/envoy.admin.v3.RoutesConfigDump","dynamic_route_configs":[{"version_info":"v1",` +
		`"route_config":{"@type":"type.googleapis.com/envoy.config.route.v3.RouteConfiguration","name":"listener~8080",` +
		`"virtual_hosts":[{"name":"vh","domains":["*"]}]},"last_updated":"2026-01-02T03:04:00Z"}]}`
	// endpointsSection is the EDS section Envoy adds for include_eds.
	endpointsSection = `{"@type":"type.googleapis.com/envoy.admin.v3.EndpointsConfigDump","dynamic_endpoint_configs":[{"version_info":"v1",` +
		`"endpoint_config":{"@type":"type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment","cluster_name":"kube_svc_8080",` +
		`"endpoints":[{"lb_endpoints":[{"endpoint":{"address":{"socket_address":{"address":"10.0.0.1","port_value":8080}}}}]}]}}]}`
	// redactedRoutes adds a request header that the header-value rule redacts.
	redactedRoutes = `{"@type":"type.googleapis.com/envoy.admin.v3.RoutesConfigDump","dynamic_route_configs":[{"version_info":"v1",` +
		`"route_config":{"@type":"type.googleapis.com/envoy.config.route.v3.RouteConfiguration","name":"listener~8080",` +
		`"virtual_hosts":[{"name":"vh","domains":["*"],"request_headers_to_add":[{"header":{"key":"authorization","value":"Bearer fake-conformance-value"}}]}]},` +
		`"last_updated":"2026-01-02T03:04:00Z"}]}`
)

// listeners is a ListenersConfigDump section with body as its fields.
func listeners(body string) string {
	sep := ""
	if body != "" {
		sep = ","
	}
	return `{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump","version_info":"v1"` + sep + body + `}`
}

// dynamicListeners is the dynamic_listeners field of entries.
func dynamicListeners(entries ...string) string {
	return `"dynamic_listeners":[` + strings.Join(entries, ",") + `]`
}

// configDump is a config dump of sections.
func configDump(sections ...string) string {
	return `{"configs":[` + strings.Join(sections, ",") + `]}`
}

// deepSection is a config dump section whose field nests arrays so the dump
// is one level deeper than depth in all.
func deepSection(depth int) string {
	return `{"@type":"type.googleapis.com/envoy.admin.v3.RoutesConfigDump","x":` +
		strings.Repeat("[", depth-2) + strings.Repeat("]", depth-2) + `}`
}

// cleanDump is an active listener and its routes.
var cleanDump = configDump(listeners(dynamicListeners(activeListener)), routesSection)

// conformanceAdmin answers the admin requests of every proxy Pod: dump for a
// config dump, with an EDS section last when include_eds asks for it, and
// valid small bodies for the rest. onDump runs before a config dump is
// answered.
func conformanceAdmin(dump string, onDump func(pod types.NamespacedName)) *targetAdmin {
	return &targetAdmin{serve: func(pod, target string) string {
		if strings.HasPrefix(target, "/config_dump") {
			if onDump != nil {
				onDump(types.NamespacedName{Namespace: "kgateway-system", Name: pod})
			}
			if strings.Contains(target, "include_eds") {
				return strings.TrimSuffix(dump, "]}") + "," + endpointsSection + "]}"
			}
			return dump
		}
		return adminBody(pod, target)
	}}
}

// answerer is the Observe transport over a server that reports a request
// write and a response, then answers 304 with one byte.
var answerer = ib.Observe(&rest.Config{})

// answer sends one answered request with ctx through the Observe transport, as
// a real scrape or log stream does, so a fake's read has a window.
func answer(ctx context.Context) {
	rt, err := rest.HTTPWrappersForConfig(answerer, answeringTransport{})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fake/", nil)
	if err != nil {
		return
	}
	if resp, err := rt.RoundTrip(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

// answeringTransport reports a request write and a response, then answers.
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

// readyLogs serves one line for every container log.
type readyLogs struct{}

func (readyLogs) Stream(ctx context.Context, _ types.NamespacedName, _ *corev1.PodLogOptions) (io.ReadCloser, error) {
	answer(ctx)
	return io.NopCloser(strings.NewReader("2026-01-02T03:04:05Z ready\n")), nil
}

// cutLogs serves proxy logs that fail after one line, so the writer keeps the
// line and marks the item truncated.
type cutLogs struct{}

func (cutLogs) Stream(ctx context.Context, pod types.NamespacedName, _ *corev1.PodLogOptions) (io.ReadCloser, error) {
	if !strings.HasPrefix(pod.Name, "http-") {
		return readyLogs{}.Stream(ctx, pod, nil)
	}
	answer(ctx)
	return io.NopCloser(io.MultiReader(strings.NewReader("2026-01-02T03:04:05Z ready\n"), errReader{})), nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("stream reset") }

// tokenMetrics is a metrics body with a query token in a label value, which
// the pattern rule redacts.
var tokenMetrics = metricsScraper{body: managed + "# TYPE http_requests_total counter\nhttp_requests_total{path=\"/login?token=fake-conformance-value\"} 1\n"}

// errorItems is a downstream collector that records n failed items, more
// than the writer lists per collector, so the manifest is cut.
type errorItems struct{ n int }

func (errorItems) Name() string { return "error-items" }
func (c errorItems) Collect(_ context.Context, _ pb.Env, s pb.Sink) error {
	for i := range c.n {
		s.Error(pb.Path{"x", fmt.Sprintf("item-%05d.txt", i)}, pb.Source{}, errors.New("failed"))
	}
	return nil
}

// longErrorItems records n failed items with long paths and no member, so
// the manifest passes its cap at --max-size 32Mi while the archive stays small.
type longErrorItems struct {
	name string
	n    int
}

func (c longErrorItems) Name() string { return c.name }
func (c longErrorItems) Collect(_ context.Context, _ pb.Env, s pb.Sink) error {
	long := strings.Repeat("a", 253)
	for i := range c.n {
		s.Error(pb.Path{"x", c.name, long, long, long, fmt.Sprintf("item-%05d.txt", i)}, pb.Source{}, errors.New("failed"))
	}
	return nil
}

// aggregatedDiscovery is the media type of the aggregated /apis answer.
const aggregatedDiscovery = "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList"

// staleDiscovery returns envtest's aggregated /apis answer with group/version
// marked Stale, which a discovery client reports as a failed group version.
func staleDiscovery(t *testing.T, env *testenv.Env, group, version string) ([]byte, string) {
	t.Helper()
	hc, err := rest.HTTPClientFor(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(env.Admin.Host, "/")+"/apis", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", aggregatedDiscovery)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	marked := false
	for _, g := range doc.Items {
		if md, _ := g["metadata"].(map[string]any); md["name"] != group {
			continue
		}
		for _, v := range g["versions"].([]any) {
			if vm := v.(map[string]any); vm["version"] == version {
				vm["freshness"], marked = "Stale", true
			}
		}
	}
	if !marked {
		t.Fatalf("no %s/%s in /apis", group, version)
	}
	b, err := json.Marshal(map[string]any{"apiVersion": "apidiscovery.k8s.io/v2", "kind": "APIGroupDiscoveryList", "metadata": map[string]any{}, "items": doc.Items})
	if err != nil {
		t.Fatal(err)
	}
	return b, resp.Header.Get("Content-Type")
}

// crossNamespaceBackend is a route in default whose backend Service is in
// namespace backend, granted by a ReferenceGrant; -n default leaves it out.
const crossNamespaceBackend = `apiVersion: v1
kind: Namespace
metadata: {name: backend}
---
apiVersion: v1
kind: Service
metadata: {name: backend-svc, namespace: backend}
spec: {ports: [{port: 8080, targetPort: 8080}]}
---
apiVersion: gateway.networking.k8s.io/v1beta1
kind: ReferenceGrant
metadata: {name: from-default, namespace: backend}
spec:
  from: [{group: gateway.networking.k8s.io, kind: HTTPRoute, namespace: default}]
  to: [{group: "", kind: Service}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: cross, namespace: default}
spec:
  parentRefs: [{name: http, namespace: kgateway-system}]
  rules: [{backendRefs: [{name: backend-svc, namespace: backend, port: 8080}]}]
status:
  parents:
    - parentRef: {group: gateway.networking.k8s.io, kind: Gateway, name: http, namespace: kgateway-system}
      controllerName: kgateway.dev/kgateway
      conditions:
        - {type: Accepted, status: "True", reason: Accepted, message: "", observedGeneration: 1, lastTransitionTime: "2026-01-01T00:00:00Z"}
        - {type: ResolvedRefs, status: "True", reason: ResolvedRefs, message: "", observedGeneration: 1, lastTransitionTime: "2026-01-01T00:00:00Z"}
`

// conformanceCase is one writer-produced fixture.
type conformanceCase struct {
	name string
	// pods are the proxy Pods of Gateway kgateway-system/http; nil means http-a.
	pods []string
	// dump is every proxy's config dump; empty means cleanDump.
	dump string
	args []string
	// fixtures replace the healthy fixture when set.
	fixtures []string
	// yaml holds extra objects for the cluster, if any.
	yaml string
	// prepare edits the hooks and config; it may add rules to env.
	prepare func(t *testing.T, env *testenv.Env, h *app.BundleTestHooks, cfg *app.Config)
	// findings are the codes the recorded check report holds; most cases have none.
	findings []string
	// check asserts what makes the archive this case.
	check func(t *testing.T, b *kgwbundle.Bundle)
}

// TestConformanceFixtures writes the writer-produced conformance fixtures of
// the kgwbundle module, one archive per case, to the directory named by
// KGWBUNDLE_CONFORMANCE_DIR. The kgwbundle testdata README says how to use it.
func TestConformanceFixtures(t *testing.T) {
	dir := os.Getenv(conformanceDirEnv)
	if dir == "" {
		t.Skip(conformanceDirEnv + " is not set")
	}
	for _, tc := range conformanceCases() {
		t.Run(tc.name, func(t *testing.T) {
			data, b := conformanceBundle(t, tc)
			recordedFindings(t, b, tc.findings)
			apiThroughModule(t, b)
			if tc.check != nil {
				tc.check(t, b)
			}
			if t.Failed() {
				return
			}
			if err := os.WriteFile(filepath.Join(dir, tc.name+".tar.gz"), data, 0o644); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// conformanceBundle runs bundle for tc against envtest and returns the archive and its reading.
func conformanceBundle(t *testing.T, tc conformanceCase) ([]byte, *kgwbundle.Bundle) {
	t.Helper()
	pods := tc.pods
	if pods == nil {
		pods = []string{"http-a"}
	}
	fixtures := []string{healthyFixture}
	if tc.fixtures != nil {
		fixtures = slices.Clone(tc.fixtures)
	}
	if len(pods) > 0 {
		fixtures = append(fixtures, proxyPods(t, pods...))
	}
	if tc.yaml != "" {
		path := filepath.Join(t.TempDir(), "extra.yaml")
		if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, path)
	}
	// One Gateway API bundle version and channel, as a real cluster has; else KGWUI-022 fires.
	env := checkEnv(t, fixtures...)
	dump := tc.dump
	if dump == "" {
		dump = cleanDump
	}
	h := app.BundleTestHooks{
		Now: func() time.Time { return bundleNow }, Dialer: conformanceAdmin(dump, nil),
		Logs: readyLogs{}, Scraper: metricsScraper{}, Check: fastHooks(metricsScraper{}),
	}
	var out, errb bytes.Buffer
	cfg := app.Config{Build: testBuild, Out: &out, Err: &errb, Now: testNow}
	if tc.prepare != nil {
		tc.prepare(t, env, &h, &cfg)
	}
	code := run(app.NewRootWithBundleHooks(cfg, h), append([]string{"--kubeconfig", env.Kubeconfig, "bundle", "-o", "-"}, tc.args...)...)
	// A failed case logs the run's stderr, which names a late or failed input.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("bundle stderr: %s", errb.String())
		}
	})
	b, err := kgwbundle.Read(bytes.NewReader(out.Bytes()), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatalf("exit %d, stderr %q: kgwbundle.Read: %v", code, errb.String(), err)
	}
	return out.Bytes(), b
}

// TestBundleProxyInventory: the manifest records the proxy list's outcome,
// on success with the replica count, so a reader tells an empty list from
// a missing one.
func TestBundleProxyInventory(t *testing.T) {
	type outcome struct {
		status   kgwbundle.ItemStatus
		replicas int
	}
	want := map[string]outcome{
		"clean":                  {kgwbundle.ItemOK, 1},
		"proxy-list-empty":       {kgwbundle.ItemOK, 0},
		"proxy-inventory-failed": {kgwbundle.ItemFailed, 0},
	}
	for _, tc := range conformanceCases() {
		w, ok := want[tc.name]
		if !ok {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			_, b := conformanceBundle(t, tc)
			// The count is always written, also 0, so the outcome is valid.
			got := b.Manifest().ProxyInventory
			if !got.Valid() || got.Status != w.status || *got.Replicas != w.replicas {
				t.Errorf("proxyInventory = %+v, want %+v", got, w)
			}
		})
	}
}

// recordedFindings fails unless the recorded check report, read through
// kgwbundle, is usable and its finding codes are exactly want, in order. Most
// fixtures want none, so no finding masks a gap.
func recordedFindings(t *testing.T, b *kgwbundle.Bundle, want []string) []kgwbundle.RecordedFinding {
	t.Helper()
	fs, _, reason := kgwbundle.DecodeCheckFindings(b)
	if reason != "" {
		t.Fatalf("recorded check report: %s", reason)
	}
	var codes []string
	for _, f := range fs {
		codes = append(codes, f.Code)
	}
	if !slices.Equal(codes, want) {
		t.Errorf("recorded findings %v, want %v", codes, want)
	}
	return fs
}

// apiThroughModule fails unless the format module reads served.json,
// crds.json and the check report's producer as usable evidence.
func apiThroughModule(t *testing.T, b *kgwbundle.Bundle) {
	t.Helper()
	s, _, reason := kgwbundle.DecodeServed(b)
	if reason != "" || !slices.ContainsFunc(s.Resources, func(r kgwbundle.ServedResource) bool {
		return r.Group == "gateway.networking.k8s.io" && r.Kind == "HTTPRoute"
	}) || s.Failures == nil {
		t.Errorf("served.json: reason %q, %d resources, failures %v", reason, len(s.Resources), s.Failures)
	}
	c, _, reason := kgwbundle.DecodeCRDs(b)
	if reason != "" || !slices.ContainsFunc(c.CRDs, func(c kgwbundle.CRD) bool {
		return c.Name == "httproutes.gateway.networking.k8s.io" && c.BundleVersion != "" && c.Channel != ""
	}) {
		t.Errorf("crds.json: reason %q, crds %+v", reason, c.CRDs)
	}
	if p, _, reason := kgwbundle.DecodeCheckProducer(b); reason != "" || p == nil || p.Kgwctl != testBuild.Version || p.Snellius == "" {
		t.Errorf("check producer: reason %q, %+v", reason, p)
	}
}

// dumpReason returns DumpEvidence's reason for the replica pod.
func dumpReason(t *testing.T, b *kgwbundle.Bundle, pod string) (kgwbundle.Dump, kgwbundle.Reason) {
	t.Helper()
	for _, r := range b.Manifest().Replicas {
		if r.Role == "proxy" && r.Pod == pod {
			return kgwbundle.DumpEvidence(b, r)
		}
	}
	t.Fatalf("no proxy replica %s", pod)
	return kgwbundle.Dump{}, ""
}

// wantDump fails unless pod's dump has reason want and holds sub.
func wantDump(t *testing.T, b *kgwbundle.Bundle, pod string, want kgwbundle.Reason, endpoints bool, subs ...string) {
	t.Helper()
	d, reason := dumpReason(t, b, pod)
	if reason != want || d.EndpointsCaptured != endpoints {
		t.Errorf("%s dump: reason %q, endpoints %v; want %q, %v", pod, reason, d.EndpointsCaptured, want, endpoints)
	}
	for _, s := range subs {
		if !bytes.Contains(d.Data, []byte(s)) {
			t.Errorf("%s dump lacks %q", pod, s)
		}
	}
}

func conformanceCases() []conformanceCase {
	usable := func(subs ...string) func(*testing.T, *kgwbundle.Bundle) {
		return func(t *testing.T, b *kgwbundle.Bundle) { wantDump(t, b, "http-a", "", true, subs...) }
	}
	lds := func(entries ...string) string { return listeners(dynamicListeners(entries...)) }
	return append([]conformanceCase{
		{name: "clean", check: usable(`"listener~8080"`, "RoutesConfigDump", "EndpointsConfigDump")},
		{name: "no-endpoints", args: []string{"--no-endpoints"}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			wantDump(t, b, "http-a", "", false)
			if d, _ := dumpReason(t, b, "http-a"); bytes.Contains(d.Data, []byte("EndpointsConfigDump")) {
				t.Error("the dump has an EDS section")
			}
		}},
		{name: "reader-role-only", prepare: func(t *testing.T, env *testenv.Env, h *app.BundleTestHooks, _ *app.Config) {
			// The real log source and port-forwarder meet a 403.
			h.Dialer, h.Logs = nil, nil
			env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "log"}, testenv.Action{Status: http.StatusForbidden})
			env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "portforward"}, testenv.Action{Status: http.StatusForbidden})
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			wantDump(t, b, "http-a", kgwbundle.ReasonNotCommitted, false)
			if rs := b.Records(kgwbundle.ConfigDumpPath("kgateway-system", "http-a")); len(rs) != 1 || rs[0].Status != kgwbundle.ItemDenied {
				t.Errorf("config dump records %+v, want one denied", rs)
			}
		}},
		{name: "listener-error-state", dump: configDump(lds(errorListener), routesSection), check: usable("error_state", "active_state")},
		{name: "rejected-listener", dump: configDump(lds(rejectedListener), routesSection), check: usable("error_state")},
		{name: "listener-section-empty", dump: configDump(listeners(""), routesSection), check: usable("ListenersConfigDump")},
		{name: "listener-section-missing", dump: configDump(routesSection), check: usable("RoutesConfigDump")},
		{name: "listener-section-undecodable", dump: configDump(listeners(`"dynamic_listeners":"not-a-list"`), routesSection),
			check: usable(`"not-a-list"`)},
		{name: "listener-null-entries", dump: configDump(listeners(`"static_listeners":[null,`+staticListener+`],`+dynamicListeners("null", activeListener)), routesSection),
			check: usable(`null`)},
		{name: "listener-last-section-fails", dump: configDump(lds(activeListener), listeners(`"dynamic_listeners":7`), routesSection),
			check: usable(`"dynamic_listeners": 7`)},
		{name: "listener-earlier-section-malformed", dump: configDump(lds(malformedListener), lds(activeListener), routesSection),
			check: usable(`"name": 9090`)},
		{name: "listener-malformed-and-error-state", dump: configDump(lds(malformedListener, errorListener), routesSection),
			check: usable(`"name": 9090`, "error_state")},
		{name: "dump-without-route-section", dump: configDump(lds(activeListener)), check: func(t *testing.T, b *kgwbundle.Bundle) {
			wantDump(t, b, "http-a", "", true)
			if d, _ := dumpReason(t, b, "http-a"); bytes.Contains(d.Data, []byte("RoutesConfigDump")) {
				t.Error("the dump has a route section")
			}
		}},
		{name: "dump-with-redactions", dump: configDump(lds(activeListener), redactedRoutes),
			prepare: func(_ *testing.T, _ *testenv.Env, h *app.BundleTestHooks, _ *app.Config) {
				h.Scraper, h.Check = tokenMetrics, fastHooks(tokenMetrics)
			}, check: func(t *testing.T, b *kgwbundle.Bundle) {
				wantDump(t, b, "http-a", "", true)
				d, _ := dumpReason(t, b, "http-a")
				if d.Record.Redactions == 0 || bytes.Contains(d.Data, []byte("fake-conformance-value")) {
					t.Errorf("dump redactions %d, data %s", d.Record.Redactions, d.Data)
				}
				// A header-pair hit is no message; a token in a metrics label is.
				metrics := "proxies/kgateway-system/http-a/metrics.txt"
				if kgwbundle.UnreliableMessages(b, d.Path) || !kgwbundle.UnreliableMessages(b, metrics) {
					t.Errorf("unreliable: dump %v, metrics %v", kgwbundle.UnreliableMessages(b, d.Path), kgwbundle.UnreliableMessages(b, metrics))
				}
			}},
		{name: "dropped-oversize-dump", dump: configDump(listeners(`"version_info":"` + strings.Repeat("x", kgwbundle.MaxPayloadSize) + `"`)),
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				wantDump(t, b, "http-a", kgwbundle.ReasonNotCommitted, false)
				rs := b.Records(kgwbundle.ConfigDumpPath("kgateway-system", "http-a"))
				if len(rs) != 1 || rs[0].Status != kgwbundle.ItemDropped || rs[0].Reason != "size cap" {
					t.Errorf("config dump records %+v, want one dropped at its size cap", rs)
				}
			}},
		{name: "dump-too-deep", dump: configDump(lds(activeListener), deepSection(kgwbundle.DefaultDumpLimits.MaxDepth)),
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				wantDump(t, b, "http-a", kgwbundle.ReasonUndecodable, false)
				if d, _ := dumpReason(t, b, "http-a"); !d.Record.Committed || !errors.Is(d.Err, kgwbundle.ErrDepth) {
					t.Errorf("dump committed %v, err %v; want committed and too deep", d.Record.Committed, d.Err)
				}
			}},
		{name: "truncated-ok-log", prepare: func(_ *testing.T, _ *testenv.Env, h *app.BundleTestHooks, _ *app.Config) {
			h.Logs = cutLogs{}
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			r, data, ok := b.Committed("proxies/kgateway-system/http-a/logs/kgateway-proxy.log")
			if !ok || r.Status != kgwbundle.ItemOK || !r.Truncated || !bytes.Contains(data, []byte("ready")) {
				t.Errorf("proxy log: committed %v, record %+v, data %q", ok, r, data)
			}
		}},
		{name: "proxy-inventory-failed", prepare: func(_ *testing.T, env *testenv.Env, _ *app.BundleTestHooks, _ *app.Config) {
			// Only the inventory lists proxy Pods by this selector.
			env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: "kgateway=kube-gateway"},
				testenv.Action{Status: http.StatusInternalServerError})
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			if rs := b.Records("proxies"); len(rs) != 1 || rs[0].Status != kgwbundle.ItemFailed {
				t.Errorf("proxy inventory records %+v, want one failed", rs)
			}
		}},
		{name: "proxy-list-empty", pods: []string{}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			for _, r := range b.Manifest().Replicas {
				if r.Role == "proxy" {
					t.Errorf("proxy replica %+v", r)
				}
			}
			for _, it := range b.Manifest().Items {
				if it.Status != kgwbundle.ItemOK {
					t.Errorf("item %s: %s", it.Path, it.Status)
				}
			}
		}},
		{name: "cut-manifest", prepare: func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
			cfg.Collectors = []pb.Collector{errorItems{n: 4100}}
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			if o := b.Omissions(); o.Items != 4 || !b.Metadata(kgwbundle.ManifestFile).Clipped {
				t.Errorf("omissions %+v, manifest %+v; want 4 items omitted", o, b.Metadata(kgwbundle.ManifestFile))
			}
		}},
		{name: "bounded-manifest", args: []string{"--max-size", "32Mi"}, prepare: func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
			cfg.Collectors = []pb.Collector{longErrorItems{name: "long-a", n: 3500}, longErrorItems{name: "long-b", n: 3500}}
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			// Fewer failed items than maxFailRecords per collector, so only Bound cuts the list.
			o := b.Omissions()
			if o.Items == 0 || o.Truncated || !b.Metadata(kgwbundle.ManifestFile).Clipped {
				t.Errorf("omissions %+v, manifest %+v; want items cut by the manifest cap", o, b.Metadata(kgwbundle.ManifestFile))
			}
			if len(b.Manifest().Items)+o.Items < 7000 {
				t.Errorf("%d items listed + %d omitted, want at least 7000", len(b.Manifest().Items), o.Items)
			}
		}},
		{name: "partial-discovery", prepare: func(t *testing.T, env *testenv.Env, _ *app.BundleTestHooks, _ *app.Config) {
			body, ctype := staleDiscovery(t, env, "batch", "v1")
			env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindDiscovery, Resource: "", Path: "/apis"},
				testenv.Action{Status: http.StatusOK, Body: body, Header: http.Header{"Content-Type": {ctype}}})
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			s, _, reason := kgwbundle.DecodeServed(b)
			if reason != "" || len(s.Failures) != 1 || s.Failures[0].Group != "batch" || s.Failures[0].Version != "v1" {
				t.Errorf("served.json: reason %q, failures %+v; want batch/v1 only", reason, s.Failures)
			}
			for _, c := range b.Collectors() {
				if c.Name == "api" && c.Status != kgwbundle.CollectorPartial {
					t.Errorf("api collector %q, want partial", c.Status)
				}
			}
		}},
		{name: "outside-bound", args: []string{"-n", "default"}, yaml: crossNamespaceBackend, check: func(t *testing.T, b *kgwbundle.Bundle) {
			s := b.Manifest().Scope
			if !slices.Equal(s.OutsideBound, []string{"backend"}) || s.OutsideBoundOmitted != 0 || b.Metadata(kgwbundle.ManifestFile).Clipped {
				t.Errorf("scope %+v, manifest %+v; want outsideBound [backend], not clipped", s, b.Metadata(kgwbundle.ManifestFile))
			}
			for _, it := range b.Manifest().Items {
				if strings.HasPrefix(it.Path, "workloads/backend/") {
					t.Errorf("item outside the bound: %s %s", it.Path, it.Status)
				}
			}
		}},
		{name: "identity-changed", pods: []string{"http-replaced"}, prepare: func(t *testing.T, env *testenv.Env, h *app.BundleTestHooks, _ *app.Config) {
			kube, err := kubernetes.NewForConfig(env.Admin)
			if err != nil {
				t.Fatal(err)
			}
			var once sync.Once
			// The Pod is replaced while its config dump is captured, once the
			// workload list of its namespace has completed, so pods.yaml always has the old Pod.
			listed := env.Proxies[0].Listed("/api/v1/namespaces/kgateway-system/pods", "")
			h.Dialer = conformanceAdmin(cleanDump, func(pod types.NamespacedName) {
				once.Do(func() {
					select {
					case <-listed:
					case <-time.After(time.Minute):
						t.Error("the workload list of kgateway-system did not complete")
					}
					replacePod(t, kube, pod)
				})
			})
		}, check: func(t *testing.T, b *kgwbundle.Bundle) {
			wantDump(t, b, "http-replaced", kgwbundle.ReasonIdentityNotVerified, false)
			if d, _ := dumpReason(t, b, "http-replaced"); d.Record.Source.Identity != "changed" {
				t.Errorf("config dump identity %q, want changed", d.Record.Source.Identity)
			}
		}},
	}, slices.Concat(installCases(), contractCases())...)
}

// replacePod deletes pod and creates a Pod of the same name, so it has a new
// UID; the replacement is deleted at cleanup.
func replacePod(t *testing.T, kube kubernetes.Interface, pod types.NamespacedName) {
	ctx := context.Background()
	pods := kube.CoreV1().Pods(pod.Namespace)
	if err := pods.Delete(ctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)}); err != nil {
		t.Error(err)
		return
	}
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "kgateway-proxy", Image: "example.com/envoy:v1"}}}}
	if _, err := pods.Create(ctx, p, metav1.CreateOptions{}); err != nil {
		t.Error(err)
		return
	}
	t.Cleanup(func() {
		_ = pods.Delete(context.Background(), pod.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)})
	})
}
