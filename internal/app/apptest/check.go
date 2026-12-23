package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptrace"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/cache"
	"github.com/DuncanDoyle/snellius/pkg/ctrlmetrics"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/proxystats"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

// Check fixtures below internal/app/testdata/check.
var (
	CheckInstall        = filepath.Join(moduleRoot, "internal/app/testdata/check/install.yaml")
	CheckController     = filepath.Join(moduleRoot, "internal/app/testdata/check/controller.yaml")
	CheckControllerDown = filepath.Join(moduleRoot, "internal/app/testdata/check/controller-down.yaml")
	CheckPolicyRejected = filepath.Join(moduleRoot, "internal/app/testdata/check/policy-rejected.yaml")
)

// Managed is the resources_managed series every owned Gateway needs, else the xDS check cannot judge.
const Managed = `# TYPE kgateway_resources_managed gauge
kgateway_resources_managed{namespace="kgateway-system",parent="http",resource="Gateway"} 1
`

// MetricsScraper serves a controller's /metrics: Body, or Managed alone.
type MetricsScraper struct{ Body string }

func (s MetricsScraper) Scrape(ctx context.Context, _ *corev1.Pod, _ int32) (io.ReadCloser, error) {
	Answer(ctx)
	if s.Body == "" {
		s.Body = Managed
	}
	return io.NopCloser(strings.NewReader(s.Body)), nil
}

// answerer is the Observe transport over a server that reports a request
// write and a response, then answers 304 with one byte.
var answerer = ib.Observe(&rest.Config{})

// Answer sends one answered request with ctx through the Observe transport, as
// a real scrape or log stream does, so a fake's read has a window.
func Answer(ctx context.Context) {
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

// FakeStats is a proxy stats source with one live proxy per Gateway.
type FakeStats struct{ Disconnected bool }

func (FakeStats) Targets(_ install.Resolved, gw objects.Ref, _ *cache.Snapshot) ([]proxystats.Target, bool) {
	return []proxystats.Target{{ID: "uid-" + gw.Name, Name: gw.Name + "-6f7c9d8b4-ax0", Gateway: gw, Addr: "fake"}}, true
}

func (FakeStats) Fetch(context.Context, proxystats.Target) ([]byte, error) {
	return []byte("fake"), nil
}

func (s FakeStats) Interpret(t proxystats.Target, _ []byte) (proxystats.PodStats, error) {
	connected, zero := !s.Disconnected, int64(0)
	return proxystats.PodStats{UID: t.ID, Name: t.Name, Gateway: t.Gateway, Connected: &connected,
		WarmingListeners: &zero, WarmingClusters: &zero, ServerState: "live"}, nil
}

var crdsGVR = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

// CheckEnv is NewEnv with one Gateway API bundle: the shared envtest mixes the
// standard and experimental channels (testenv README), which is KGWUI-022 in
// every report. It labels the experimental CRDs as the standard bundle and restores them at cleanup.
func CheckEnv(t *testing.T, fixtures ...string) *testenv.Env {
	t.Helper()
	env := NewEnv(t, testenv.Options{Fixtures: fixtures})
	dc, err := dynamic.NewForConfig(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	crds := dc.Resource(crdsGVR)
	list, err := crds.List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const version, channel = "gateway.networking.k8s.io/bundle-version", "gateway.networking.k8s.io/channel"
	for _, crd := range list.Items {
		a := crd.GetAnnotations()
		if !strings.HasSuffix(crd.GetName(), ".gateway.networking.x-k8s.io") || a[channel] == "standard" && a[version] == "v1.7.0" {
			continue
		}
		patch := func(v, c string) {
			body, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{version: v, channel: c}}})
			if _, err := crds.Patch(context.Background(), crd.GetName(), types.MergePatchType, body, metav1.PatchOptions{}); err != nil {
				t.Errorf("label CRD %s: %v", crd.GetName(), err)
			}
		}
		patch("v1.7.0", "standard")
		t.Cleanup(func() { patch(a[version], a[channel]) })
	}
	return env
}

// FastHooks keep each run short: a quiet period of 200ms and a first-publish wait of 1s.
func FastHooks(s ctrlmetrics.Scraper) app.CheckTestHooks {
	return app.CheckTestHooks{Scraper: s, Quiet: 200 * time.Millisecond, FirstPublishWait: time.Second}
}

// StatsRegistry is the default registry with src as its proxy stats source.
func StatsRegistry(src proxystats.Source) *extension.Registry {
	return extension.New(extension.WithProxyStatsSource(src))
}

// RunCheck runs the root command built with reg and h against env's kubeconfig.
func RunCheck(t *testing.T, env *testenv.Env, reg *extension.Registry, h app.CheckTestHooks, args ...string) Result {
	t.Helper()
	var out, errb bytes.Buffer
	root := app.NewRootWithCheckHooks(app.Config{Registry: reg, Build: TestBuild, Out: &out, Err: &errb, Now: TestNow}, h)
	start := time.Now()
	code := Run(root, append([]string{"--kubeconfig", env.Kubeconfig}, args...)...)
	return Result{Code: code, Stdout: out.String(), Stderr: errb.String(), Took: time.Since(start)}
}

// FindingCodes returns the codes of the error and warning findings in a JSON check document.
func FindingCodes(t *testing.T, stdout string) []string {
	t.Helper()
	var doc struct {
		Item struct {
			Installs []struct {
				Findings []struct{ Code, Severity string }
			}
		}
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	var out []string
	for _, in := range doc.Item.Installs {
		for _, f := range in.Findings {
			if f.Severity != "info" {
				out = append(out, f.Code)
			}
		}
	}
	return out
}

// AcmeDetector claims Deployments labelled acme=acme for a downstream pack
// whose controller name is not kgateway's, so its installs never compete for
// kgateway's Gateways.
type AcmeDetector struct{}

func (AcmeDetector) Name() string { return "acme" }
func (AcmeDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "acme"})
}
func (AcmeDetector) ControllerPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "acme"})
}
func (AcmeDetector) ProxySelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "proxy"})
}
func (AcmeDetector) Detect(d *appsv1.Deployment) (install.Install, bool) {
	return install.Install{Namespace: d.Namespace, Name: d.Name, Container: "acme", ControllerNames: []string{"example.com/acme"}}, true
}

// SharedIDDetector is AcmeDetector whose installs take kgateway-system's
// default ID, as a downstream detector's custom ID can.
type SharedIDDetector struct{ AcmeDetector }

func (SharedIDDetector) Detect(d *appsv1.Deployment) (install.Install, bool) {
	in, ok := AcmeDetector{}.Detect(d)
	in.CustomID = "kgateway-system.kgateway"
	return in, ok
}
