package bundlecmd_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/kinds"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/bundletest"
	"github.com/DuncanDoyle/kgwctl/internal/print"
	"github.com/DuncanDoyle/kgwctl/internal/proxydump"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

// runBundleWith runs `bundle args` with reg (nil for the default) and hooks; hooks.Now defaults to bundleNow.
func runBundleWith(t *testing.T, kubeconfig string, reg *extension.Registry, hooks app.BundleTestHooks, args ...string) apptest.Result {
	t.Helper()
	var out, errb bytes.Buffer
	if hooks.Now == nil {
		hooks.Now = func() time.Time { return bundleNow }
	}
	cfg := app.Config{Registry: reg, Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow}
	code := apptest.Run(app.NewRootWithBundleHooks(cfg, hooks), append([]string{"--kubeconfig", kubeconfig, "bundle"}, args...)...)
	return apptest.Result{Code: code, Stdout: out.String(), Stderr: errb.String()}
}

// archiveWith is runBundleWith to stdout, extracted; a non-zero exit fails the test.
func archiveWith(t *testing.T, kubeconfig string, reg *extension.Registry, hooks app.BundleTestHooks, args ...string) bundletest.Archive {
	t.Helper()
	r := runBundleWith(t, kubeconfig, reg, hooks, append([]string{"-o", "-"}, args...)...)
	if r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Stderr)
	}
	return bundletest.Extract(t, strings.NewReader(r.Stdout))
}

// proxyPods writes Running proxy Pods of Gateway kgateway-system/http, one per name.
func proxyPods(t *testing.T, names ...string) string {
	t.Helper()
	var docs []string
	for _, n := range names {
		docs = append(docs, proxyPodYAML(n))
	}
	path := filepath.Join(t.TempDir(), "proxies.yaml")
	if err := os.WriteFile(path, []byte(strings.Join(docs, "---\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func proxyPodYAML(name string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata:\n  name: " + name + "\n  namespace: kgateway-system\n" +
		"  labels: {kgateway: kube-gateway, app.kubernetes.io/component: proxy, app.kubernetes.io/name: http,\n" +
		"    app.kubernetes.io/instance: http, gateway.networking.k8s.io/gateway-name: http}\n" +
		"  annotations: {gateway.kgateway.dev/gateway-full-name: http}\n" +
		"spec: {containers: [{name: kgateway-proxy, image: cr.kgateway.dev/kgateway-dev/envoy-wrapper:v2.5.0}]}\n" +
		"status: {phase: Running}\n"
}

// fakeAdmin is a proxydump.Dialer that answers each Pod's admin request with
// serve's body, or fails as serve says.
type fakeAdmin struct {
	serve func(pod types.NamespacedName) (body string, err error)
}

func (f fakeAdmin) Dial(_ context.Context, pod types.NamespacedName, _ int) (io.ReadWriteCloser, func(), error) {
	body, err := f.serve(pod)
	var remote error
	if err != nil {
		var st apierrors.APIStatus
		if errors.As(err, &st) {
			return nil, nil, err // a rejected upgrade
		}
		remote = err // the kubelet's error stream fails the read
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil || remote != nil {
			return
		}
		fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	}()
	if remote != nil {
		return failingConn{client, remote}, func() { client.Close() }, nil
	}
	return client, func() { client.Close() }, nil
}

// failingConn takes the request, then fails every read with err.
type failingConn struct {
	net.Conn
	err error
}

func (c failingConn) Read([]byte) (int, error) { return 0, c.err }

func serverInfo(version string) string {
	return `{"version":"` + version + `","state":"LIVE","command_line_options":{"concurrency":2}}`
}

// versionDoc is cluster/version.json.
type versionDoc struct {
	Client struct{ Version string } `json:"client"`
	Server *struct {
		GitVersion string `json:"gitVersion"`
	} `json:"server"`
	Installs []struct {
		ID, Controller string
		Proxies        []struct{ Gateway, Version string }
	} `json:"installs"`
	Observed []struct {
		Namespace, Pod, Version, Status string
	} `json:"observed"`
}

// itemsDoc is the manifest's item list.
type itemsDoc struct {
	Item struct {
		Items []struct {
			Path, Status string
			Source       struct{ Pod, Identity, Operation string }
		} `json:"items"`
	} `json:"item"`
}

func readVersion(t *testing.T, a bundletest.Archive) versionDoc {
	t.Helper()
	b, ok := a.File("cluster/version.json")
	if !ok {
		t.Fatal("archive lacks cluster/version.json")
	}
	var v versionDoc
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("version.json: %v\n%s", err, b)
	}
	return v
}

func readItems(t *testing.T, a bundletest.Archive) itemsDoc {
	t.Helper()
	b, _ := a.File("manifest.json")
	var d itemsDoc
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestVersionFile: version.json holds the discovery server version, the
// install's controller and proxy image tags and one observed entry per proxy
// replica; a denied replica has no version, a replaced Pod is recorded as
// changed, a terminating one is captured, a label-only one is never dialled,
// and kubelet error text never reaches the archive. The production
// port-forwarder's denial is denied too.
func TestVersionFile(t *testing.T) {
	const canary = "kgwctl-canary-kubelet-stream"
	// A label-only Pod is unverified; a Pod held by a finalizer is deleted below, so it is terminating.
	// The proxy Deployment gives the install its proxy image tag.
	extra := filepath.Join(t.TempDir(), "extra.yaml")
	unverified := strings.Replace(proxyPodYAML("http-unverified"), "  annotations: {gateway.kgateway.dev/gateway-full-name: http}\n", "", 1)
	terminating := strings.Replace(proxyPodYAML("http-terminating"), "  labels:", "  finalizers: [example.com/hold]\n  labels:", 1)
	const labels = "{app.kubernetes.io/name: http, app.kubernetes.io/instance: http, gateway.networking.k8s.io/gateway-name: http}"
	deployment := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: http\n  namespace: kgateway-system\n" +
		"  labels: {app.kubernetes.io/managed-by: kgateway, app.kubernetes.io/component: proxy, app.kubernetes.io/name: http,\n" +
		"    app.kubernetes.io/instance: http, gateway.networking.k8s.io/gateway-name: http}\n" +
		"spec:\n  replicas: 1\n  selector: {matchLabels: " + labels + "}\n" +
		"  template:\n    metadata: {labels: " + labels + "}\n" +
		"    spec: {containers: [{name: kgateway-proxy, image: cr.kgateway.dev/kgateway-dev/envoy-wrapper:v2.5.0}]}\n"
	if err := os.WriteFile(extra, []byte(unverified+"---\n"+terminating+"---\n"+deployment), 0o600); err != nil {
		t.Fatal(err)
	}
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture, proxyPods(t, "http-a", "http-b", "http-denied", "http-err", "http-replaced"), extra}})
	kube, err := kubernetes.NewForConfig(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	pods := kube.CoreV1().Pods("kgateway-system")
	if err := pods.Delete(t.Context(), "http-terminating", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		patch := []byte(`{"metadata":{"finalizers":null}}`)
		_, _ = pods.Patch(context.Background(), "http-terminating", types.MergePatchType, patch, metav1.PatchOptions{})
	})
	var (
		mu     sync.Mutex
		dialed = map[string]bool{}
	)
	admin := fakeAdmin{serve: func(pod types.NamespacedName) (string, error) {
		mu.Lock()
		dialed[pod.Name] = true
		mu.Unlock()
		switch pod.Name {
		case "http-terminating":
			return serverInfo("ddd/1.36.1/Clean/RELEASE/BoringSSL"), nil
		case "http-a":
			return serverInfo("aaa/1.36.1/Clean/RELEASE/BoringSSL"), nil
		case "http-b":
			return serverInfo("bbb/1.37.0/Clean/RELEASE/BoringSSL"), nil
		case "http-denied":
			return "", apierrors.NewForbidden(schema.GroupResource{Resource: "pods/portforward"}, pod.Name, errors.New(canary))
		case "http-err":
			return "", errors.New("port-forward to port 19000 failed: " + canary)
		}
		// The Pod is replaced while it is captured.
		ctx := context.Background()
		if err := kube.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)}); err != nil {
			return "", err
		}
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "kgateway-proxy", Image: "example.com/envoy:v1"}}}}
		if _, err := kube.CoreV1().Pods(pod.Namespace).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			return "", err
		}
		return serverInfo("ccc/1.36.1/Clean/RELEASE/BoringSSL"), nil
	}}

	// proxy-admin is skipped: its dials would also replace http-replaced.
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Dialer: admin}, "--skip", "check,proxy-admin")
	v := readVersion(t, a)
	if v.Server == nil || v.Server.GitVersion == "" {
		t.Errorf("server version missing: %+v", v.Server)
	}
	if v.Client.Version != apptest.TestBuild.Version {
		t.Errorf("client %q, want %q", v.Client.Version, apptest.TestBuild.Version)
	}
	if len(v.Installs) != 1 || v.Installs[0].Controller != "2.5.0" {
		t.Fatalf("installs %+v, want the controller image tag 2.5.0", v.Installs)
	}
	if !slices.ContainsFunc(v.Installs[0].Proxies, func(p struct{ Gateway, Version string }) bool {
		return p.Gateway == "kgateway-system/http" && p.Version == "2.5.0"
	}) {
		t.Errorf("proxies %+v, want kgateway-system/http at image tag 2.5.0", v.Installs[0].Proxies)
	}
	if dialed["http-unverified"] {
		t.Error("the unverified Pod was dialled")
	}
	got := map[string]string{}
	for _, o := range v.Observed {
		got[o.Pod] = o.Status + " " + o.Version
	}
	want := map[string]string{
		"http-a":           "ok aaa/1.36.1/Clean/RELEASE/BoringSSL",
		"http-b":           "ok bbb/1.37.0/Clean/RELEASE/BoringSSL",
		"http-denied":      "denied ",
		"http-err":         "failed ",
		"http-replaced":    "ok ccc/1.36.1/Clean/RELEASE/BoringSSL",
		"http-terminating": "ok ddd/1.36.1/Clean/RELEASE/BoringSSL",
		"http-unverified":  "skipped ",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("observed %v, want %v", got, want)
	}
	assertMembers(t, a, []string{"proxies/kgateway-system/http-a/server_info.json", "proxies/kgateway-system/http-replaced/server_info.json"},
		[]string{"proxies/kgateway-system/http-denied/server_info.json", "proxies/kgateway-system/http-err/server_info.json"})
	ids := map[string]string{}
	for _, it := range readItems(t, a).Item.Items {
		if strings.HasSuffix(it.Path, "/server_info.json") {
			ids[it.Source.Pod] = it.Status + " " + it.Source.Identity
			if it.Source.Operation != "server-info" {
				t.Errorf("%s operation %q", it.Path, it.Source.Operation)
			}
		}
	}
	if ids["http-a"] != "ok verified" || ids["http-replaced"] != "ok changed" || ids["http-denied"] != "denied " {
		t.Errorf("server_info items %v", ids)
	}
	fileHas(t, a, "errors.txt", "proxies/kgateway-system/http-denied/server_info.json", "403 Forbidden")
	bundletest.AssertNoCanary(t, a, []string{canary})

	// The production port-forwarder through the guard: a 403 upgrade is denied.
	hits := env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "portforward"}, testenv.Action{Status: http.StatusForbidden, Body: []byte(canary)})
	a = archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{}, "--skip", "check")
	if hits.N() == 0 {
		t.Fatal("no port-forward request reached the API server")
	}
	for _, o := range readVersion(t, a).Observed {
		if o.Pod != "http-unverified" && (o.Status != "denied" || o.Version != "") {
			t.Errorf("production dialer: %+v, want denied without a version", o)
		}
	}
	bundletest.AssertNoCanary(t, a, []string{canary})
}

// timeRe matches the RFC 3339 times check output carries.
var timeRe = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$`)

// normalizeJSON parses b and replaces every RFC 3339 time with "T".
func normalizeJSON(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		case string:
			if timeRe.MatchString(x) {
				return "T"
			}
		}
		return v
	}
	return walk(v)
}

// TestCheckCollectorMatchesCheck: check/check.json is `check -o json` with the
// same -n, apart from times, the producer and each install's controller uid.
func TestCheckCollectorMatchesCheck(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckController)
	reg := apptest.StatsRegistry(apptest.FakeStats{})
	r := apptest.RunCheck(t, env, reg, apptest.FastHooks(apptest.MetricsScraper{}), "check", "-o", "json", "-n", "kgateway-system")
	if r.Stdout == "" {
		t.Fatalf("check printed nothing; exit %d, stderr %q", r.Code, r.Stderr)
	}
	a := archiveWith(t, env.Kubeconfig, reg, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "-n", "kgateway-system", "--skip", "version")
	got, ok := a.File("check/check.json")
	if !ok {
		t.Fatal("archive lacks check/check.json")
	}
	g, w := normalizeJSON(t, got), normalizeJSON(t, []byte(r.Stdout))
	// The producer and the install uids are the fields the bundle adds.
	item := g.(map[string]any)["item"].(map[string]any)
	delete(item, "producer")
	for _, in := range item["installs"].([]any) {
		ref := in.(map[string]any)["install"].(map[string]any)
		if uid, _ := ref["uid"].(string); uid == "" {
			t.Errorf("install %v has no uid", ref["id"])
		}
		delete(ref, "uid")
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("check.json differs from check -o json:\n got %s\nwant %s", got, r.Stdout)
	}
}

// TestBundleManifestSchemaVersion: the bundle's enveloped members carry the
// current schema version. version.json is not enveloped, so it has none.
func TestBundleManifestSchemaVersion(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckController)
	a := archiveWith(t, env.Kubeconfig, apptest.StatsRegistry(apptest.FakeStats{}), app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "-n", "kgateway-system")
	for path, want := range map[string]string{"manifest.json": print.SchemaVersion, "check/check.json": print.SchemaVersion, "cluster/version.json": ""} {
		b, ok := a.File(path)
		if !ok {
			t.Fatalf("archive lacks %s", path)
		}
		var doc struct{ SchemaVersion string }
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if doc.SchemaVersion != want {
			t.Errorf("%s schemaVersion %q, want %q", path, doc.SchemaVersion, want)
		}
	}
}

// TestCheckCollectorDenialBody: a list denied with a pattern-free body is
// recorded as 403 Forbidden; the body never reaches the archive.
func TestCheckCollectorDenialBody(t *testing.T) {
	const canary = "kgwctl-canary-denial-body"
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	body := []byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"` + canary + `"}`)
	hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.HTTPRoutes}, testenv.Action{Status: http.StatusForbidden, Body: body})
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
	if hits.N() == 0 {
		t.Fatal("the rule never applied")
	}
	b, _ := a.File("check/check.json")
	var doc struct {
		Item struct {
			Incomplete []struct{ Input, State, Reason string } `json:"incomplete"`
		} `json:"item"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("check.json: %v\n%s", err, b)
	}
	if !slices.ContainsFunc(doc.Item.Incomplete, func(in struct{ Input, State, Reason string }) bool {
		return strings.HasPrefix(in.Input, "httproutes") && in.State == "denied" && strings.Contains(in.Reason, "403 Forbidden")
	}) {
		t.Errorf("check.json incomplete %+v, want httproutes denied with 403 Forbidden", doc.Item.Incomplete)
	}
	fileHas(t, a, "errors.txt", "resources/gateway.networking.k8s.io/HTTPRoute", "check/gateway.networking.k8s.io/httproutes", "403 Forbidden")
	if _, ok := a.File("run.log"); !ok {
		t.Error("archive lacks run.log")
	}
	bundletest.AssertNoCanary(t, a, []string{canary})
}

// TestCheckCollectorOnlyDenial: an input only check reads is denied
// (--skip resources). check.json is kept, the manifest records the denial
// and errors.txt gets the cluster-wide reader grant line.
func TestCheckCollectorOnlyDenial(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.HTTPRoutes}, testenv.Action{Status: http.StatusForbidden})
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version,resources")
	if hits.N() == 0 {
		t.Fatal("the rule never applied")
	}
	if _, ok := a.File("check/check.json"); !ok {
		t.Error("archive lacks check/check.json")
	}
	const path = "check/gateway.networking.k8s.io/httproutes"
	found := false
	for _, it := range readItems(t, a).Item.Items {
		found = found || it.Path == path && it.Status == "denied" && it.Source.Operation == "check"
	}
	if !found {
		t.Errorf("manifest items %+v, want %s denied by check", readItems(t, a).Item.Items, path)
	}
	fileHas(t, a, "errors.txt", path, "403 Forbidden")
	_, grants := grantLines(t, a)
	if want := []string{"grant: get, list and watch cluster-wide: see the kgwctl-reader ClusterRole in docs/rbac.yaml"}; !slices.Equal(grants, want) {
		t.Errorf("grant lines %q, want %q", grants, want)
	}
}

// TestCheckCollectorProxyPodsDenial: check's denied proxy-Pod watch, a
// pseudo-resource, is recorded at a valid path.
func TestCheckCollectorProxyPodsDenial(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	sel := testenv.ProxyPodSelector(extension.New())
	hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: sel}, testenv.Action{Status: http.StatusForbidden})
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version,resources")
	if hits.N() == 0 {
		t.Fatal("the rule never applied")
	}
	const path = "check/core/pods-proxy"
	found := false
	for _, it := range readItems(t, a).Item.Items {
		found = found || it.Path == path && it.Status == "denied" && it.Source.Operation == "check"
	}
	if !found {
		t.Errorf("manifest items %+v, want %s denied by check", readItems(t, a).Item.Items, path)
	}
	if b, _ := a.File("errors.txt"); strings.Contains(string(b), "[invalid]") {
		t.Errorf("errors.txt has an invalid path:\n%s", b)
	}
}

// TestCheckCollectorRedirectBody: a terminal 3xx whose Status body carries a
// pattern-free value is recorded by code only; the body reaches no member.
func TestCheckCollectorRedirectBody(t *testing.T) {
	const canary = "kgwctl-canary-redirect-body"
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	body := []byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":300,"message":"` + canary + `"}`)
	hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.HTTPRoutes}, testenv.Action{Status: http.StatusMultipleChoices, Body: body})
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
	if hits.N() == 0 {
		t.Fatal("the rule never applied")
	}
	b, _ := a.File("check/check.json")
	var doc struct {
		Item struct {
			Incomplete []struct{ Input, State, Reason string } `json:"incomplete"`
		} `json:"item"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("check.json: %v\n%s", err, b)
	}
	if !slices.ContainsFunc(doc.Item.Incomplete, func(in struct{ Input, State, Reason string }) bool {
		return strings.HasPrefix(in.Input, "httproutes") && strings.Contains(in.Reason, "300 Multiple Choices")
	}) {
		t.Errorf("check.json incomplete %+v, want httproutes with 300 Multiple Choices", doc.Item.Incomplete)
	}
	bundletest.AssertNoCanary(t, a, []string{canary})
}

// TestBundleRedirectLocation: a 3xx is never followed, and its Location value
// reaches no member; net/http would quote it in its error text.
func TestBundleRedirectLocation(t *testing.T) {
	const canary = "kgwctl-canary-location"
	for name, loc := range map[string]string{
		"unparseable":  "%zz " + canary,
		"opaque":       "x:" + canary,
		"foreign host": "//" + canary + ".invalid/p",
		// Same path, new query: the rule matches again, so it loops.
		"same-origin loop": "?" + canary,
	} {
		t.Run(name, func(t *testing.T) {
			env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
			hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.HTTPRoutes}, testenv.Action{
				Status: http.StatusFound,
				Body:   []byte(`{}`),
				Header: http.Header{"Location": {loc}},
			})
			a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
			if hits.N() == 0 {
				t.Fatal("the rule never applied")
			}
			fileHas(t, a, "errors.txt", "resources/gateway.networking.k8s.io/HTTPRoute")
			bundletest.AssertNoCanary(t, a, []string{canary})
		})
	}
}

// TestCheckCollectorUnwatchedRoute: check names team-b's route, which the
// install's discovery selector leaves out, with KGWUI-004.
func TestCheckCollectorUnwatchedRoute(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t)}})
	a := archiveWith(t, env.Kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
	b, _ := a.File("check/check.json")
	var doc struct {
		Item struct {
			Installs []struct {
				Findings []json.RawMessage `json:"findings"`
			} `json:"installs"`
		} `json:"item"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("check.json: %v\n%s", err, b)
	}
	for _, ic := range doc.Item.Installs {
		for _, f := range ic.Findings {
			s := string(f)
			if strings.Contains(s, `"KGWUI-004"`) && strings.Contains(s, "team-b") && strings.Contains(s, "route-b") {
				return
			}
		}
	}
	t.Errorf("check.json has no KGWUI-004 for team-b/route-b:\n%s", b)
}

// TestBundleMetadataCanaries: canaries in the context name, a --redact-header
// value, the -o path and a map key reach no member or member name; the map key
// stays only in its own object.
func TestBundleMetadataCanaries(t *testing.T) {
	const (
		ctxName = "arn:aws:eks:eu-west-1:000000000000:cluster/prod?token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.kgwctl-canary-ctx"
		header  = "x-kgwctl-canary-hdr"
		mapKey  = "kgwctl-canary-mapkey"
	)
	route := "apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: canary\n  namespace: default\n" +
		"  annotations: {" + mapKey + ": \"Bearer kgwctl-canary-mapval\"}\nspec: {parentRefs: [{name: http, namespace: kgateway-system}]}\n"
	fixture := filepath.Join(t.TempDir(), "route.yaml")
	if err := os.WriteFile(fixture, []byte(route), 0o600); err != nil {
		t.Fatal(err)
	}
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture, fixture}})

	cfg, err := clientcmd.LoadFromFile(env.Kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Contexts[ctxName] = cfg.Contexts[cfg.CurrentContext]
	delete(cfg.Contexts, cfg.CurrentContext)
	cfg.CurrentContext = ctxName
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, kubeconfig); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "kgwctl-canary-out.tar.gz")
	r := runBundleWith(t, kubeconfig, nil, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "-o", out, "--redact-header", header)
	if r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Stderr)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a := bundletest.Extract(t, f)
	own := "resources/gateway.networking.k8s.io/HTTPRoute/default/canary.yaml"
	fileHas(t, a, own, mapKey)
	for i := range a.Members {
		if strings.TrimPrefix(a.Members[i].Name, a.Root+"/") == own {
			a.Members[i].Data = bytes.ReplaceAll(a.Members[i].Data, []byte(mapKey), nil)
		}
	}
	if _, ok := a.File("check/check.json"); !ok {
		t.Error("archive lacks check/check.json")
	}
	bundletest.AssertNoCanary(t, a, []string{"kgwctl-canary-ctx", header, "kgwctl-canary-out", mapKey, "kgwctl-canary-mapval"})
}

// TestBundleRegistryAlias: a registry kind resolving to core secrets is never
// requested, even with an admin kubeconfig; it is an error line and the run exits 0.
func TestBundleRegistryAlias(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	reg := extension.New(extension.WithKinds(kinds.Descriptor{Kind: "Secret", Resource: "secrets", Versions: []string{"v1"}, Namespaced: true}))
	a := archiveWith(t, env.Kubeconfig, reg, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
	if slices.ContainsFunc(env.Proxies[0].Requests(), func(r string) bool { return strings.Contains(r, "/secrets") }) {
		t.Error("a secrets request reached the API server")
	}
	fileHas(t, a, "errors.txt", "resources/core/Secret")
	if _, ok := a.File("check/check.json"); !ok {
		t.Error("archive lacks check/check.json")
	}
}

var _ proxydump.Dialer = fakeAdmin{}

// TestBundleCheckRejectedPolicy: the bundle's check.json carries KGWUI-002 for
// a rejected policy and no KGWUI-003.
func TestBundleCheckRejectedPolicy(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckController, apptest.CheckPolicyRejected)
	a := archiveWith(t, env.Kubeconfig, apptest.StatsRegistry(apptest.FakeStats{}), app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "--skip", "version")
	b, ok := a.File("check/check.json")
	if !ok {
		t.Fatal("archive lacks check/check.json")
	}
	codes := apptest.FindingCodes(t, string(b))
	if !slices.Contains(codes, "KGWUI-002") || slices.Contains(codes, "KGWUI-003") {
		t.Errorf("codes %v, want KGWUI-002 and no KGWUI-003\n%s", codes, b)
	}
}

// TestBundleCheckRecordsProducer: check/check.json names the kgwctl and
// Snellius versions, the main module and registry kind of the build that
// wrote it, and each install's controller Deployment UID, the archived
// controller copy's; kgwbundle reads them back. `check -o json` carries none.
func TestBundleCheckRecordsProducer(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckController)
	reg := apptest.StatsRegistry(apptest.FakeStats{})
	// Test binaries before Go 1.27 carry no module deps, so the build info is injected.
	const snellius = "v0.0.0-producer-test"
	for _, tc := range []struct {
		name, module string
		custom       bool
		wantModule   string
		wantRegistry string
	}{
		{"stock", "github.com/DuncanDoyle/kgwctl", false, "github.com/DuncanDoyle/kgwctl", kgwbundle.RegistryStock},
		{"downstream main with its own registry", "example.test/vendorctl", true, "example.test/vendorctl", kgwbundle.RegistryCustom},
		{"no main module", "", false, kgwbundle.Unknown, kgwbundle.RegistryStock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := apptest.FastHooks(apptest.MetricsScraper{})
			h.BuildInfo = func() (*debug.BuildInfo, bool) {
				return &debug.BuildInfo{Main: debug.Module{Path: tc.module}, Deps: []*debug.Module{{Path: "github.com/DuncanDoyle/snellius", Version: snellius}}}, true
			}
			var out, errb bytes.Buffer
			cfg := app.Config{Registry: reg, CustomRegistry: tc.custom, Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow}
			hooks := app.BundleTestHooks{Now: func() time.Time { return bundleNow }, Check: h}
			args := []string{"--kubeconfig", env.Kubeconfig, "bundle", "-o", "-", "-n", "kgateway-system", "--skip", "version"}
			if code := apptest.Run(app.NewRootWithBundleHooks(cfg, hooks), args...); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errb.String())
			}
			bdl, err := kgwbundle.Read(bytes.NewReader(out.Bytes()), kgwbundle.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			rep, _, reason := kgwbundle.DecodeCheck(bdl)
			if reason != "" || rep.Producer == nil || len(rep.Installs) != 1 {
				t.Fatalf("DecodeCheck: %+v, %q", rep, reason)
			}
			want := kgwbundle.Producer{Kgwctl: apptest.TestBuild.Version, Snellius: snellius, Module: tc.wantModule, Registry: tc.wantRegistry}
			if *rep.Producer != want {
				t.Errorf("producer %+v, want %+v", *rep.Producer, want)
			}
			in := rep.Installs[0]
			copyUID := archivedUID(t, bundletest.Extract(t, bytes.NewReader(out.Bytes())), "install/"+in.Namespace+"/"+in.Name+".yaml")
			if in.UID == kgwbundle.Unknown || in.UID != copyUID {
				t.Errorf("install uid %q, want the archived controller copy's %q", in.UID, copyUID)
			}
		})
	}
	r := apptest.RunCheck(t, env, reg, apptest.FastHooks(apptest.MetricsScraper{}), "check", "-o", "json", "-n", "kgateway-system")
	var live struct {
		Item struct {
			Installs []struct {
				Install map[string]any `json:"install"`
			} `json:"installs"`
			Producer any `json:"producer"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &live); err != nil {
		t.Fatal(err)
	}
	if live.Item.Producer != nil || len(live.Item.Installs) != 1 || live.Item.Installs[0].Install["uid"] != nil {
		t.Errorf("check -o json has a producer or an install uid:\n%s", r.Stdout)
	}
}

// archivedUID is the metadata.uid of the object archived at path.
func archivedUID(t *testing.T, a bundletest.Archive, path string) string {
	t.Helper()
	b, ok := a.File(path)
	if !ok {
		t.Fatalf("archive lacks %s", path)
	}
	var obj struct {
		Metadata struct {
			UID string `json:"uid"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(b, &obj); err != nil || obj.Metadata.UID == "" {
		t.Fatalf("%s: uid %q, %v", path, obj.Metadata.UID, err)
	}
	return obj.Metadata.UID
}

// TestBundleCheckRecordsCompare: a recorded KGWUI-005 keeps the exact compare
// key and reason of `check -o json` through the archive and the pattern pass,
// and kgwbundle reads it as present. With KGWBUNDLE_CONFORMANCE_DIR set, the
// archive is also written there as a conformance fixture.
func TestBundleCheckRecordsCompare(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckControllerDown)
	reg := apptest.StatsRegistry(apptest.FakeStats{})
	live := apptest.RunCheck(t, env, reg, apptest.FastHooks(apptest.MetricsScraper{}), "check", "-o", "json", "-n", "kgateway-system")
	var doc struct {
		Item struct {
			Installs []struct {
				Findings []struct {
					Code    string
					Compare *struct{ Key, Reason string }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(live.Stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var wantKey, wantReason string
	for _, in := range doc.Item.Installs {
		for _, f := range in.Findings {
			if f.Code == "KGWUI-005" && f.Compare != nil {
				wantKey, wantReason = f.Compare.Key, f.Compare.Reason
			}
		}
	}
	if wantKey == "" || wantReason == "" {
		t.Fatalf("check -o json has no KGWUI-005 with compare key and reason:\n%s", live.Stdout)
	}
	r := runBundleWith(t, env.Kubeconfig, reg, app.BundleTestHooks{Check: apptest.FastHooks(apptest.MetricsScraper{})}, "-o", "-", "--skip", "version")
	if r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Stderr)
	}
	b, err := kgwbundle.Read(strings.NewReader(r.Stdout), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fs, _, reason := kgwbundle.DecodeCheckFindings(b)
	if reason != "" {
		t.Fatalf("DecodeCheckFindings reason %q", reason)
	}
	found := false
	for _, f := range fs {
		if f.Code != "KGWUI-005" {
			continue
		}
		found = true
		if f.CompareState != kgwbundle.ComparePresent || f.CompareKey != wantKey || f.CompareReason != wantReason {
			t.Errorf("KGWUI-005 compare %v %q %q, want present %q %q", f.CompareState, f.CompareKey, f.CompareReason, wantKey, wantReason)
		}
	}
	if !found {
		t.Fatalf("no recorded KGWUI-005 in %+v", fs)
	}
	if dir := os.Getenv(conformanceDirEnv); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "check-compare.tar.gz"), []byte(r.Stdout), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
