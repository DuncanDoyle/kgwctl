package bundlecmd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/bundletest"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

const bundleCanaries = "testdata/bundle/canaries.yaml"

// gwDir and kgwDir are the resource directories of the Gateway API and kgateway groups.
const (
	gwDir  = "resources/gateway.networking.k8s.io/"
	kgwDir = "resources/gateway.kgateway.dev/"
)

// ownershipFixture writes the cluster state of TestClusterStateOwnership and
// returns its path: a kgateway install whose discovery selector leaves out
// team-b, a second controller (example.com/other) with its GatewayClass,
// Gateway and HTTPRoute in other-only, a kept route in team-c, and
// Deployments in team-a (shared with a kgateway Gateway), team-c, other-only
// and team-b.
func ownershipFixture(t *testing.T) string {
	t.Helper()
	const fixture = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: kgateway
  namespace: kgateway-system
  labels: {kgateway: kgateway, app.kubernetes.io/name: kgateway, app.kubernetes.io/component: controller}
spec:
  selector: {matchLabels: {kgateway: kgateway}}
  template:
    metadata:
      labels: {kgateway: kgateway, app.kubernetes.io/name: kgateway, app.kubernetes.io/component: controller}
    spec:
      containers:
        - name: kgateway
          image: cr.kgateway.dev/kgateway-dev/kgateway:v2.5.0
          env:
            - name: KGW_DISCOVERY_NAMESPACE_SELECTORS
              value: '[{"matchExpressions":[{"key":"kubernetes.io/metadata.name","operator":"NotIn","values":["team-b"]}]}]'
---
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata: {name: kgateway}
spec: {controllerName: kgateway.dev/kgateway}
---
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata: {name: other}
spec: {controllerName: example.com/other}
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: gw, namespace: team-a}
spec:
  gatewayClassName: kgateway
  listeners: [{name: http, protocol: HTTP, port: 8080, allowedRoutes: {namespaces: {from: All}}}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: route-a, namespace: team-a}
spec: {parentRefs: [{name: gw}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: route-b, namespace: team-b}
spec: {parentRefs: [{name: gw, namespace: team-a}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: route-c, namespace: team-c}
spec: {parentRefs: [{name: gw, namespace: team-a}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: edge, namespace: other-only}
spec:
  gatewayClassName: other
  listeners: [{name: http, protocol: HTTP, port: 8080}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: edge-route, namespace: other-only}
spec: {parentRefs: [{name: edge}]}
`
	deployment := func(ns, name string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: " + name + ", namespace: " + ns + "}\n" +
			"spec:\n  selector: {matchLabels: {app: " + name + "}}\n  template:\n    metadata: {labels: {app: " + name + "}}\n" +
			"    spec: {containers: [{name: app, image: example.com/" + name + ":v1}]}\n"
	}
	body := strings.Join([]string{fixture, deployment("team-a", "other-app"), deployment("team-c", "app-c"), deployment("other-only", "other-app"), deployment("team-b", "app-b")}, "---\n")
	path := filepath.Join(t.TempDir(), "ownership.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// bundleArchive runs bundle to stdout and extracts the archive.
func bundleArchive(t *testing.T, env *testenv.Env, args ...string) bundletest.Archive {
	t.Helper()
	r := runBundle(t, env.Kubeconfig, nil, append([]string{"-o", "-"}, args...)...)
	if r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Stderr)
	}
	return bundletest.Extract(t, strings.NewReader(r.Stdout))
}

// assertMembers fails for each of present that a lacks and each of absent it has.
func assertMembers(t *testing.T, a bundletest.Archive, present, absent []string) {
	t.Helper()
	for _, p := range present {
		if _, ok := a.File(p); !ok {
			t.Errorf("archive lacks %s", p)
		}
	}
	for _, p := range absent {
		if _, ok := a.File(p); ok {
			t.Errorf("archive has %s", p)
		}
	}
}

// membersUnder returns the member names under prefix, relative to the root.
func membersUnder(a bundletest.Archive, prefix string) []string {
	var out []string
	for _, m := range a.Members {
		if n := strings.TrimPrefix(m.Name, a.Root+"/"); strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	return out
}

// fileHas fails unless member path contains each of subs.
func fileHas(t *testing.T, a bundletest.Archive, path string, subs ...string) {
	t.Helper()
	b, ok := a.File(path)
	if !ok {
		t.Errorf("archive lacks %s", path)
		return
	}
	for _, s := range subs {
		if !bytes.Contains(b, []byte(s)) {
			t.Errorf("%s lacks %q", path, s)
		}
	}
}

// TestClusterStateArchive: the resources, workloads and install collectors
// write design §4 paths, and canaries in the cluster never reach the archive.
func TestClusterStateArchive(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture, bundleCanaries}})
	a := bundleArchive(t, env)
	assertMembers(t, a, []string{
		gwDir + "GatewayClass/_cluster/kgateway.yaml",
		gwDir + "Gateway/kgateway-system/http.yaml",
		gwDir + "HTTPRoute/default/example.yaml",
		kgwDir + "TrafficPolicy/default/tenant-headers.yaml",
		kgwDir + "GatewayExtension/kgateway-system/ext-auth.yaml",
		"workloads/kgateway-system/deployments.yaml",
		"workloads/kgateway-system/pods.yaml",
		"workloads/kgateway-system/services.yaml",
		"workloads/kgateway-system/events.yaml",
		"install/kgateway-system/kgateway.yaml",
		"install/_cluster/kgateway.yaml",
	}, nil)
	for _, m := range membersUnder(a, "") {
		if strings.Contains(m, "/secrets") || strings.Contains(m, "/configmaps") || strings.Contains(m, "/Secret/") || strings.Contains(m, "/ConfigMap/") {
			t.Errorf("member %s", m)
		}
	}
	fileHas(t, a, kgwDir+"TrafficPolicy/default/tenant-headers.yaml", "x-tenant-key", "[redacted]")
	fileHas(t, a, kgwDir+"GatewayExtension/kgateway-system/ext-auth.yaml", "x-tenant")
	fileHas(t, a, "workloads/kgateway-system/events.yaml", "kind: List", "Bearer [redacted]")
	fileHas(t, a, "install/kgateway-system/kgateway.yaml", "cr.kgateway.dev/kgateway-dev/kgateway:v2.5.0")
	bundletest.AssertNoCanary(t, a, []string{"kgwctl-canary-last-applied", "kgwctl-canary-tenant-key",
		"kgwctl-canary-headers-to-add", "kgwctl-canary-event-message"})
	for _, req := range env.Proxies[0].Requests() {
		if strings.Contains(req, "/secrets") || strings.Contains(req, "/configmaps") {
			t.Errorf("request sent: %s", req)
		}
	}
}

// TestClusterStateScope: -n team-a, also with --all-controllers, writes no
// member outside team-a and the install namespace, though team-c's route is
// kept by ownership and scope; GatewayClasses stay under _cluster.
func TestClusterStateScope(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t)}})
	outside := func(t *testing.T, a bundletest.Archive) {
		t.Helper()
		for _, m := range membersUnder(a, "") {
			if strings.Contains(m, "team-b") || strings.Contains(m, "team-c") || strings.Contains(m, "other-only") {
				t.Errorf("member %s is outside -n team-a", m)
			}
		}
	}

	a := bundleArchive(t, env, "-n", "team-a")
	outside(t, a)
	assertMembers(t, a, []string{gwDir + "GatewayClass/_cluster/kgateway.yaml", gwDir + "HTTPRoute/team-a/route-a.yaml",
		"workloads/team-a/deployments.yaml", "install/_cluster/kgateway.yaml"}, []string{gwDir + "GatewayClass/_cluster/other.yaml"})
	// team-b's route is out of the bound, so it is never listed nor counted.
	if ex := excludedCounts(t, a); ex["gateway.networking.k8s.io/HTTPRoute scope"] != 0 {
		t.Errorf("excluded %v: team-b's route was listed", ex)
	}
	for _, req := range env.Proxies[0].Requests() {
		for _, ns := range []string{"team-b", "team-c", "other-only"} {
			if strings.Contains(req, "/namespaces/"+ns+"/") {
				t.Errorf("request outside the -n bound: %s", req)
			}
		}
	}

	// --all-controllers lifts ownership, never the -n bound; GatewayClasses are cluster-scoped.
	a = bundleArchive(t, env, "--all-controllers", "-n", "team-a")
	outside(t, a)
	assertMembers(t, a, []string{gwDir + "GatewayClass/_cluster/other.yaml", "install/_cluster/other.yaml",
		gwDir + "GatewayClass/_cluster/kgateway.yaml", "workloads/team-a/deployments.yaml"}, nil)
}

// excludedCounts returns the manifest's exclusions as "group/Kind reason" counts.
func excludedCounts(t *testing.T, a bundletest.Archive) map[string]int {
	t.Helper()
	var doc bundleScopeDoc
	mf, _ := a.File("manifest.json")
	if err := json.Unmarshal(mf, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range doc.Item.Excluded {
		out[e.Kind+" "+e.Reason] = e.Count
	}
	return out
}

// bundleScopeDoc is the part of manifest.json the ownership test reads.
type bundleScopeDoc struct {
	Item struct {
		Scope struct {
			Installs []struct {
				Discovery struct {
					Mode      string   `json:"mode"`
					Unwatched []string `json:"unwatched"`
				} `json:"discovery"`
			} `json:"installs"`
			WorkloadNamespaces []string `json:"workloadNamespaces"`
		} `json:"scope"`
		Excluded []struct {
			Kind, Reason string
			Count        int
		} `json:"excluded"`
	} `json:"item"`
}

// TestClusterStateOwnership: another controller's objects, and workloads in
// namespaces only it uses, are left out; a shared namespace keeps every
// Deployment; a selector excluding team-b leaves out team-b and records it;
// --all-controllers keeps everything.
func TestClusterStateOwnership(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t)}})
	foreign := []string{
		gwDir + "GatewayClass/_cluster/other.yaml",
		gwDir + "Gateway/other-only/edge.yaml",
		gwDir + "HTTPRoute/other-only/edge-route.yaml",
		"install/_cluster/other.yaml",
		"workloads/other-only/deployments.yaml",
		gwDir + "HTTPRoute/team-b/route-b.yaml",
		"workloads/team-b/deployments.yaml",
	}
	ours := []string{
		gwDir + "GatewayClass/_cluster/kgateway.yaml",
		gwDir + "Gateway/team-a/gw.yaml",
		gwDir + "HTTPRoute/team-a/route-a.yaml",
		gwDir + "HTTPRoute/team-c/route-c.yaml",
		"workloads/team-c/deployments.yaml",
		"install/_cluster/kgateway.yaml",
		"install/kgateway-system/kgateway.yaml",
	}

	a := bundleArchive(t, env)
	assertMembers(t, a, ours, foreign)
	if m := membersUnder(a, "workloads/other-only/"); len(m) != 0 {
		t.Errorf("workloads from a namespace only the other controller uses: %v", m)
	}
	fileHas(t, a, "workloads/team-a/deployments.yaml", "name: other-app")
	mf, _ := a.File("manifest.json")
	var doc bundleScopeDoc
	if err := json.Unmarshal(mf, &doc); err != nil {
		t.Fatal(err)
	}
	if ins := doc.Item.Scope.Installs; len(ins) != 1 || ins[0].Discovery.Mode != "selectors" || !slices.Contains(ins[0].Discovery.Unwatched, "team-b") {
		t.Errorf("manifest scope %+v, want selectors with team-b unwatched", doc.Item.Scope)
	}
	excluded := excludedCounts(t, a)
	want := map[string]int{
		"gateway.networking.k8s.io/HTTPRoute scope":        1,
		"gateway.networking.k8s.io/HTTPRoute ownership":    1,
		"gateway.networking.k8s.io/Gateway ownership":      1,
		"gateway.networking.k8s.io/GatewayClass ownership": 1,
	}
	for k, n := range want {
		if excluded[k] != n {
			t.Errorf("excluded %q = %d, want %d (all: %v)", k, excluded[k], n, excluded)
		}
	}

	a = bundleArchive(t, env, "--all-controllers")
	assertMembers(t, a, append(ours, foreign...), nil)
	fileHas(t, a, "workloads/other-only/deployments.yaml", "name: other-app")
}

// TestClusterStateUnregisteredKinds: UDPRoute, which the Snellius registry
// lacks, follows the registry kinds' rules. A UDPRoute on the other
// controller's Gateway is left out and counted; a kept one adds its backend
// Service's namespace to the workload namespaces.
func TestClusterStateUnregisteredKinds(t *testing.T) {
	const udp = `apiVersion: gateway.networking.k8s.io/v1
kind: UDPRoute
metadata: {name: udp-edge, namespace: other-only}
spec: {parentRefs: [{name: edge}], rules: [{backendRefs: [{name: dns, port: 53}]}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: UDPRoute
metadata: {name: udp-a, namespace: team-a}
spec: {parentRefs: [{name: gw}], rules: [{backendRefs: [{name: dns, namespace: udp-backend, port: 53}]}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: dns, namespace: udp-backend}
spec:
  selector: {matchLabels: {app: dns}}
  template:
    metadata: {labels: {app: dns}}
    spec: {containers: [{name: dns, image: example.com/dns:v1}]}
`
	path := filepath.Join(t.TempDir(), "udp.yaml")
	if err := os.WriteFile(path, []byte(udp), 0o600); err != nil {
		t.Fatal(err)
	}
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t), path}})
	a := bundleArchive(t, env)
	assertMembers(t, a, []string{gwDir + "UDPRoute/team-a/udp-a.yaml", "workloads/udp-backend/deployments.yaml"},
		[]string{gwDir + "UDPRoute/other-only/udp-edge.yaml"})
	if ex := excludedCounts(t, a); ex["gateway.networking.k8s.io/UDPRoute ownership"] != 1 {
		t.Errorf("excluded %v, want one UDPRoute left out by ownership", ex)
	}
	var doc bundleScopeDoc
	mf, _ := a.File("manifest.json")
	if err := json.Unmarshal(mf, &doc); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(doc.Item.Scope.WorkloadNamespaces, "udp-backend") {
		t.Errorf("workload namespaces %v, want udp-backend", doc.Item.Scope.WorkloadNamespaces)
	}
}

// TestClusterStateBackendNamespaces: a kept route's backend in another
// namespace adds its Services, EndpointSlices and Namespace record; under -n
// none of them is requested, written or recorded as an item, and the scope's
// outsideBound names the namespace (design §5.1, R18).
func TestClusterStateBackendNamespaces(t *testing.T) {
	const backend = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: route-x, namespace: team-a}
spec:
  parentRefs: [{name: gw}]
  rules: [{backendRefs: [{name: backend-svc, namespace: backend-ns, port: 80}]}]
---
apiVersion: v1
kind: Service
metadata: {name: backend-svc, namespace: backend-ns}
spec: {ports: [{port: 80, targetPort: 8080}]}
---
apiVersion: discovery.k8s.io/v1
kind: EndpointSlice
metadata: {name: backend-svc-x1, namespace: backend-ns, labels: {kubernetes.io/service-name: backend-svc}}
addressType: IPv4
endpoints: [{addresses: [10.0.0.7]}]
ports: [{name: http, port: 8080, protocol: TCP}]
`
	path := filepath.Join(t.TempDir(), "backend.yaml")
	if err := os.WriteFile(path, []byte(backend), 0o600); err != nil {
		t.Fatal(err)
	}
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t), path}})
	// backendItems are the manifest's records under the backend namespace.
	backendItems := func(a bundletest.Archive) map[string]string {
		out := map[string]string{}
		for _, it := range readManifest(t, a).Item.Items {
			if strings.HasPrefix(it.Path, "workloads/backend-ns/") {
				out[it.Path] = it.Status
			}
		}
		return out
	}
	// wireScope is the manifest scope as the format module reads it.
	wireScope := func(a bundletest.Archive) kgwbundle.Scope {
		b, _ := a.File("manifest.json")
		var env struct {
			Item kgwbundle.Manifest `json:"item"`
		}
		if err := kgwbundle.DecodeJSON(b, &env, kgwbundle.DefaultJSONLimits); err != nil {
			t.Fatal(err)
		}
		return env.Item.Scope
	}

	a := bundleArchive(t, env)
	if s := wireScope(a); s.OutsideBound != nil || s.OutsideBoundOmitted != 0 {
		t.Errorf("without -n, scope outsideBound %v (+%d)", s.OutsideBound, s.OutsideBoundOmitted)
	}
	assertMembers(t, a, []string{"workloads/backend-ns/namespace.yaml", "workloads/team-a/namespace.yaml",
		"workloads/kgateway-system/endpointslices.yaml"}, nil)
	fileHas(t, a, "workloads/backend-ns/services.yaml", "name: backend-svc")
	fileHas(t, a, "workloads/backend-ns/endpointslices.yaml", "kind: EndpointSlice", "name: backend-svc-x1", "10.0.0.7")
	fileHas(t, a, "workloads/team-a/namespace.yaml", "kind: Namespace", "kubernetes.io/metadata.name: team-a")
	if got := backendItems(a); got["workloads/backend-ns/services.yaml"] != "ok" || got["workloads/backend-ns/endpointslices.yaml"] != "ok" {
		t.Errorf("without -n, backend items %v, want ok", got)
	}

	before := len(env.Proxies[0].Requests())
	a = bundleArchive(t, env, "-n", "team-a")
	if m := membersUnder(a, "workloads/backend-ns/"); len(m) != 0 {
		t.Errorf("-n team-a wrote %v", m)
	}
	assertMembers(t, a, []string{"workloads/team-a/namespace.yaml", "workloads/kgateway-system/namespace.yaml",
		"workloads/team-a/endpointslices.yaml"}, nil)
	if got := backendItems(a); len(got) != 0 {
		t.Errorf("-n team-a: backend items %v, want none", got)
	}
	if s := wireScope(a); !slices.Equal(s.OutsideBound, []string{"backend-ns"}) || s.OutsideBoundOmitted != 0 {
		t.Errorf("-n team-a: scope outsideBound %v (+%d), want [backend-ns]", s.OutsideBound, s.OutsideBoundOmitted)
	}
	for _, req := range env.Proxies[0].Requests()[before:] {
		if strings.Contains(req, "/namespaces/backend-ns") {
			t.Errorf("request outside the -n bound: %s", req)
		}
	}
}

// TestBundleAPIState: under -n the api collector still records the served
// kinds and the Gateway API CRDs' metadata, cluster-scoped. A denied CRD list
// is a denied item, never an empty crds.json (design §5.1).
func TestBundleAPIState(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t)}})
	collector := func(a bundletest.Archive) string {
		for _, c := range readManifest(t, a).Item.Collectors {
			if c.Name == "api" {
				return c.Status
			}
		}
		return ""
	}

	a := bundleArchive(t, env, "-n", "team-a")
	b, _ := a.File("cluster/served.json")
	var served struct {
		Resources []struct {
			Group, Version, Resource, Kind string
			Namespaced                     bool
		}
		Failures []any
	}
	if err := json.Unmarshal(b, &served); err != nil {
		t.Fatalf("served.json %q: %v", b, err)
	}
	type gvr struct{ g, v, r, k string }
	got := map[gvr]bool{}
	for _, r := range served.Resources {
		got[gvr{r.Group, r.Version, r.Resource, r.Kind}] = r.Namespaced
	}
	for k, ns := range map[gvr]bool{{"gateway.networking.k8s.io", "v1", "httproutes", "HTTPRoute"}: true,
		{"gateway.networking.k8s.io", "v1", "gatewayclasses", "GatewayClass"}: false, {"", "v1", "pods", "Pod"}: true,
		{"gateway.kgateway.dev", "v1alpha1", "trafficpolicies", "TrafficPolicy"}: true} {
		if n, ok := got[k]; !ok || n != ns {
			t.Errorf("served.json: %v present %t namespaced %t, want namespaced %t", k, ok, n, ns)
		}
	}
	if served.Failures == nil || len(served.Failures) != 0 {
		t.Errorf("served.json failures %v, want an empty list", served.Failures)
	}
	fileHas(t, a, "cluster/crds.json", `"name": "gateways.gateway.networking.k8s.io"`, `"bundleVersion": "v1.7.0"`,
		`"channel": "standard"`, `"name": "xlistenersets.gateway.networking.x-k8s.io"`)
	if b, _ := a.File("cluster/crds.json"); bytes.Contains(b, []byte("openAPIV3Schema")) || bytes.Contains(b, []byte("kgateway.dev")) {
		t.Errorf("crds.json holds a schema or a non-Gateway API CRD: %s", b)
	}
	if s := collector(a); s != "ok" {
		t.Errorf("api collector %q, want ok", s)
	}

	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.CRDsResource}, testenv.Action{Status: http.StatusForbidden})
	a = bundleArchive(t, env, "-n", "team-a")
	assertMembers(t, a, []string{"cluster/served.json"}, []string{"cluster/crds.json"})
	var status string
	for _, it := range readManifest(t, a).Item.Items {
		if it.Path == "cluster/crds.json" {
			status = it.Status
		}
	}
	if status != "denied" {
		t.Errorf("cluster/crds.json item %q, want denied", status)
	}
	if s := collector(a); s != "partial" {
		t.Errorf("api collector %q, want partial", s)
	}
}

// TestBundleSkipLogs: --skip logs writes no logs/ member and records the
// collector skipped with reason flag, with no errors.txt line and no
// pods/log request; without it, the same cluster gets log requests.
func TestBundleSkipLogs(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture, proxyPods(t, "http-a")}})
	isLog := func(req string) bool { p, _, _ := strings.Cut(req, "?"); return strings.HasSuffix(p, "/log") }

	bundleArchive(t, env)
	if !slices.ContainsFunc(env.Proxies[0].Requests(), isLog) {
		t.Fatal("no pods/log request without --skip logs; the check below proves nothing")
	}
	before := len(env.Proxies[0].Requests())

	a := bundleArchive(t, env, "--skip", "logs")
	for _, m := range membersUnder(a, "") {
		if strings.Contains(m, "/logs/") {
			t.Errorf("member %s", m)
		}
	}
	var found bool
	for _, c := range readManifest(t, a).Item.Collectors {
		if c.Name == "logs" {
			found = true
			if c.Status != "skipped" || c.Reason != "flag" {
				t.Errorf("logs collector %s (%s), want skipped (flag)", c.Status, c.Reason)
			}
		}
	}
	if !found {
		t.Error("no logs collector in the manifest")
	}
	if b, _ := a.File("errors.txt"); strings.Contains(string(b), "log") {
		t.Errorf("errors.txt:\n%s", b)
	}
	for _, req := range env.Proxies[0].Requests()[before:] {
		if isLog(req) {
			t.Errorf("request with --skip logs: %s", req)
		}
	}
}
