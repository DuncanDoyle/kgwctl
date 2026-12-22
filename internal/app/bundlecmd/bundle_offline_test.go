package bundlecmd_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/cache"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/health"
	"github.com/DuncanDoyle/snellius/pkg/install"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	"github.com/DuncanDoyle/snellius/pkg/offline"
	"github.com/DuncanDoyle/snellius/pkg/process"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
)

// calls counts every call into a downstream hook.
type calls struct{ n atomic.Int64 }

// widgetDetector finds Deployments labelled widget=controller, which no stock detector claims.
type widgetDetector struct{ c *calls }

func (d widgetDetector) Name() string { d.c.n.Add(1); return "widget" }
func (d widgetDetector) ControllerSelector() labels.Selector {
	d.c.n.Add(1)
	return labels.SelectorFromSet(labels.Set{"widget": "controller"})
}
func (d widgetDetector) ControllerPodSelector() labels.Selector {
	d.c.n.Add(1)
	return labels.SelectorFromSet(labels.Set{"widget": "controller"})
}
func (d widgetDetector) ProxySelector() labels.Selector {
	d.c.n.Add(1)
	return labels.SelectorFromSet(labels.Set{"widget": "proxy"})
}
func (d widgetDetector) Detect(dep *appsv1.Deployment) (install.Install, bool) {
	d.c.n.Add(1)
	return install.Install{Namespace: dep.Namespace, Name: dep.Name, Container: "widget",
		ControllerNames: []string{"example.com/widget"}}, true
}

// widgetCheck is a downstream check that records each call.
type widgetCheck struct{ c *calls }

func (c widgetCheck) Name() string { c.c.n.Add(1); return "widget" }
func (c widgetCheck) Inputs() health.InputSet {
	c.c.n.Add(1)
	return health.InputSet{}
}
func (c widgetCheck) Run(health.RunContext) ([]health.Finding, health.CheckResult) {
	c.c.n.Add(1)
	return nil, health.CheckResult{Name: "widget", OK: true}
}

// widgetProcess is a downstream process source that records each call.
type widgetProcess struct{ c *calls }

func (p widgetProcess) Controller(install.Resolved, *cache.Snapshot) process.Set {
	p.c.n.Add(1)
	return process.Set{}
}
func (p widgetProcess) Proxies(install.Resolved, objects.Ref, *cache.Snapshot) process.Set {
	p.c.n.Add(1)
	return process.Set{}
}

// widgetRegistry is the stock registry plus a pack whose detector, check and process source record calls.
func widgetRegistry(c *calls) *extension.Registry {
	return extension.New(extension.WithPack(extension.Pack{Name: "widget", Detectors: []install.Detector{widgetDetector{c}},
		Checks: []health.Check{widgetCheck{c}}, Impl: extension.Impl{Process: widgetProcess{c}}}))
}

// widgetInstall is a controller only the widget detector finds.
const widgetInstall = `apiVersion: v1
kind: Namespace
metadata: {name: widget-system}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: widget
  namespace: widget-system
  labels: {widget: controller}
spec:
  replicas: 1
  selector: {matchLabels: {app: widget}}
  template:
    metadata: {labels: {app: widget, widget: controller}}
    spec: {containers: [{name: widget, image: example.com/widget:v1}]}
status: {observedGeneration: 1, replicas: 1, updatedReplicas: 1, readyReplicas: 1, availableReplicas: 1}
---
apiVersion: v1
kind: Pod
metadata:
  name: widget-5c7d9-abcde
  namespace: widget-system
  labels: {app: widget, widget: controller, pod-template-hash: 5c7d9}
spec: {containers: [{name: widget, image: example.com/widget:v1}]}
status:
  phase: Running
  conditions: [{type: Ready, status: "True"}]
`

// analyzeWith runs bundle analyze on archive with cfg and hooks, and returns
// the exit code and the analysis the command built. built, if set, runs once
// the root command is built and before it runs.
func analyzeWith(t *testing.T, archive []byte, cfg app.Config, h app.BundleTestHooks, built func()) (int, bundleview.Analysis, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(src, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	cfg.Build, cfg.Out, cfg.Err, cfg.Now = apptest.TestBuild, &out, &errb, apptest.TestNow
	var got bundleview.Analysis
	seen := false
	h.Analyzed = func(a bundleview.Analysis) { got, seen = a, true }
	root := app.NewRootWithBundleHooks(cfg, h)
	if built != nil {
		built()
	}
	code := apptest.Run(root, "bundle", "analyze", src, "-o", "json")
	if !seen {
		t.Fatalf("exit %d, no analysis; stderr %q", code, errb.String())
	}
	return code, got, errb.String()
}

// decided reports whether the result decided check/branch for some install.
func decided(r *offline.Result, check, branch string) bool {
	for _, in := range r.Installs {
		for _, b := range in.Branches {
			if b.Check == check && b.Branch == branch && b.State == bundleview.BranchDecided {
				return true
			}
		}
	}
	return false
}

// TestOfflineStockRegistry: the offline run uses the stock registry only
// (design §15.2a). A stock build decides 005 and the controller 021 on
// writer/clean; a build whose registry adds a detector, a check and a
// process source never calls them offline, and the install only that
// detector finds reads as a selection shortfall.
func TestOfflineStockRegistry(t *testing.T) {
	t.Run("stock build on writer/clean", func(t *testing.T) {
		code, a, stderr := analyzeWith(t, conformance(t, "writer/clean"), app.Config{}, app.BundleTestHooks{}, nil)
		o := a.Offline()
		if code != 0 || !o.Ran {
			t.Fatalf("exit %d, ran %v (%s); stderr %q", code, o.Ran, o.Error, stderr)
		}
		for _, b := range bundleview.EvaluatedBranches {
			if !decided(o.Result, b.Check, b.Branch) {
				t.Errorf("%s/%s not decided", b.Check, b.Branch)
			}
		}
	})

	t.Run("downstream registry", func(t *testing.T) {
		// The capture: a bundle run whose registry finds the widget install.
		var capture calls
		env := apptest.CheckEnv(t, writeFixture(t, "widget.yaml", widgetInstall))
		var out, errb bytes.Buffer
		h := app.BundleTestHooks{Now: func() time.Time { return bundleNow }, Dialer: conformanceAdmin(cleanDump, nil),
			Logs: readyLogs{}, Scraper: apptest.MetricsScraper{}, Check: apptest.FastHooks(apptest.MetricsScraper{})}
		cfg := app.Config{Registry: widgetRegistry(&capture), CustomRegistry: true, Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow}
		apptest.Run(app.NewRootWithBundleHooks(cfg, h), "--kubeconfig", env.Kubeconfig, "bundle", "-o", "-")
		b, err := kgwbundle.Read(bytes.NewReader(out.Bytes()), kgwbundle.ReadOptions{})
		if err != nil {
			t.Fatalf("read capture: %v; stderr %q", err, errb.String())
		}
		if in := b.Manifest().Scope.Installs; len(in) != 1 || in[0].Namespace != "widget-system" || in[0].Deployment != "widget" {
			t.Fatalf("selected installs = %+v, want widget-system/widget", in)
		}
		if capture.n.Load() == 0 {
			t.Fatal("the capture never called the widget hooks")
		}

		// The analysis: the same kind of build, with fresh recorders that count from the run on.
		var analysis calls
		code, a, stderr := analyzeWith(t, out.Bytes(), app.Config{Registry: widgetRegistry(&analysis), CustomRegistry: true},
			app.BundleTestHooks{}, func() { analysis.n.Store(0) })
		if n := analysis.n.Load(); n != 0 {
			t.Errorf("bundle analyze called the downstream hooks %d times, want 0", n)
		}
		o := a.Offline()
		if !o.Ran {
			t.Fatalf("offline run did not run: %s", o.Error)
		}
		if s := o.Selection; s.Selected != 1 || s.Decided != 0 || s.Shortfall != 1 {
			t.Errorf("selection = %+v, want one selected install and a shortfall of 1", s)
		}
		// The shortfall is the selection gap, so nothing else found exits 2 (design §15.6).
		if code != 2 || !slices.ContainsFunc(a.Coverage.Gaps, func(g bundleview.Gap) bool {
			return g.Kind == bundleview.GapOffline && g.Subject == bundleview.GapSubjectSelection && g.Count == 1
		}) {
			t.Errorf("exit %d, gaps %+v; want 2 with a selection gap; stderr %q", code, a.Coverage.Gaps, stderr)
		}
	})
}

// TestOfflineRunHook: the OfflineRun hook replaces the runner per invocation;
// an error or a panic is the run gap and the command still prints one envelope.
func TestOfflineRunHook(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, offline.Input, offline.Options) (*offline.Result, error)
		want string
	}{
		{"error", func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
			return nil, errors.New("engine refused")
		}, "engine refused"},
		{"panic", func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
			panic("boom")
		}, "boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, a, _ := analyzeWith(t, conformance(t, "writer/clean"), app.Config{}, app.BundleTestHooks{OfflineRun: tc.run}, nil)
			if o := a.Offline(); o.Ran || !strings.Contains(o.Error, tc.want) {
				t.Errorf("offline = ran %v, error %q; want the run gap with %q", o.Ran, o.Error, tc.want)
			}
			// The run gap alone exits 2.
			if code != 2 || a.Recomputed.Ran {
				t.Errorf("exit %d, recomputed.ran %v; want 2 and false", code, a.Recomputed.Ran)
			}
		})
	}
}
