package app_test

import (
	"bytes"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

// readBundle runs bundle to stdout with reg and reads the archive through kgwbundle.
func readBundle(t *testing.T, env *testenv.Env, reg *extension.Registry, args ...string) (*kgwbundle.Bundle, result) {
	t.Helper()
	r := runBundleWith(t, env.Kubeconfig, reg, app.BundleTestHooks{Check: fastHooks(metricsScraper{})}, append([]string{"-o", "-"}, args...)...)
	b, err := kgwbundle.Read(bytes.NewReader([]byte(r.stdout)), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatalf("exit %d, stderr %q: kgwbundle.Read: %v", r.code, r.stderr, err)
	}
	return b, r
}

// foundInstall returns the found install ns/deployment.
func foundInstall(t *testing.T, found []kgwbundle.FoundInstall, ns, deployment string) kgwbundle.FoundInstall {
	t.Helper()
	i := slices.IndexFunc(found, func(f kgwbundle.FoundInstall) bool { return f.Namespace == ns && f.Deployment == deployment })
	if i < 0 {
		t.Fatalf("no found install %s/%s in %+v", ns, deployment, found)
	}
	return found[i]
}

// installDetected fails unless b's install detection meets the necessary
// conditions, and returns its found installs.
func installDetected(t *testing.T, b *kgwbundle.Bundle) []kgwbundle.FoundInstall {
	t.Helper()
	d, found, reason := b.InstallDetection()
	if reason != "" {
		t.Errorf("InstallDetection: %q (detection %+v)", reason, d)
	}
	return found
}

// TestDetectionClusterWide is the gate of design §14.6: under -n, install
// detection still watches controller Deployments and Pods in every
// namespace, so -n never makes it incomplete.
func TestDetectionClusterWide(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{ownershipFixture(t)}})
	b, r := readBundle(t, env, nil, "-n", "team-a")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var deps, pods bool
	for _, req := range env.Proxies[0].Requests() {
		// Detection lists by its detectors' label selectors; the collectors list by namespace.
		if !strings.Contains(req, "labelSelector=") {
			continue
		}
		deps = deps || strings.HasPrefix(req, "GET /apis/apps/v1/deployments?")
		pods = pods || strings.HasPrefix(req, "GET /api/v1/pods?")
	}
	if !deps || !pods {
		t.Errorf("detection listed Deployments cluster-wide %v, Pods %v; want both", deps, pods)
	}
	s := b.Manifest().Scope
	if len(s.Installs) != 1 || s.Installs[0].Namespace != "kgateway-system" {
		t.Errorf("installs %+v, want kgateway-system's though -n is team-a", s.Installs)
	}
	f := foundInstall(t, installDetected(t, b), "kgateway-system", "kgateway")
	if !f.Selected || f.Generation < 1 || f.UID == "" || f.ScopeSource != kgwbundle.ScopeFromTemplate {
		t.Errorf("found %+v, want selected, read from the template (no controller Pod)", f)
	}
}

// TestDetectionTwoInstalls: with --install, the manifest records both
// installs of the cluster with their scopes, and selects one (Review Focus 4).
func TestDetectionTwoInstalls(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{twoInstalls}})
	b, _ := readBundle(t, env, nil, "--install", "kgw-a.kgateway")
	found := installDetected(t, b)
	if len(found) != 2 {
		t.Fatalf("found %+v, want both installs", found)
	}
	for ns, sel := range map[string]bool{"kgw-a": true, "kgw-b": false} {
		f := foundInstall(t, found, ns, "kgateway")
		team := "team-" + strings.TrimPrefix(ns, "kgw-")
		if f.Selected != sel || f.ScopeSource != kgwbundle.ScopeFromPod || !b.SelectorsWhole(f.Discovery) ||
			!slices.Equal(f.Discovery.Selectors, []string{"kubernetes.io/metadata.name=" + team}) || len(f.Pods) != 1 ||
			f.ScopePod == nil || *f.ScopePod != (kgwbundle.PodRef{Name: f.Pods[0].Name, UID: f.Pods[0].UID}) ||
			f.Discovery.Source != "snellius M-4 (interim): KGW_DISCOVERY_NAMESPACE_SELECTORS on pod" {
			t.Errorf("found %+v, want selected %v, scope %s read from its Pod", f, sel, team)
		}
	}
}

// TestDetectionDenied: a 403 on the controller Deployment list leaves
// detection incomplete and Found empty, so no competitor is ruled out.
func TestDetectionDenied(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{healthyFixture}})
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "deployments.apps"}, testenv.Action{Status: http.StatusForbidden})
	b, _ := readBundle(t, env, nil)
	d, found, reason := b.InstallDetection()
	if reason != kgwbundle.ReasonDetectionIncomplete || d.Reason != kgwbundle.DetectionDenied || found == nil || len(found) != 0 {
		t.Errorf("InstallDetection: %q, detection %+v, found %+v; want incomplete, denied, empty", reason, d, found)
	}
}

// competitor is a second controller install in ns, with one Ready Pod, that
// watches the namespaces selectors (a KGW_DISCOVERY_NAMESPACE_SELECTORS value)
// match. kind "kgateway" is detected by kgateway's detector, "acme" by acmeDetector.
func competitor(kind, ns, selectors string) string {
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %[1]s
  namespace: %[2]s
  labels: {%[1]s: %[1]s, app.kubernetes.io/component: controller}
spec:
  selector: {matchLabels: {app: %[2]s}}
  template:
    metadata: {labels: {%[1]s: %[1]s, app: %[2]s}}
    spec:
      containers:
        - name: %[1]s
          image: example.com/%[1]s:v2.5.0
          env: [{name: KGW_DISCOVERY_NAMESPACE_SELECTORS, value: '%[3]s'}]
---
apiVersion: v1
kind: Pod
metadata:
  name: %[1]s-0
  namespace: %[2]s
  labels: {%[1]s: %[1]s, app: %[2]s, pod-template-hash: abc12}
spec:
  containers:
    - name: %[1]s
      image: example.com/%[1]s:v2.5.0
      env: [{name: KGW_DISCOVERY_NAMESPACE_SELECTORS, value: '%[3]s'}]
status:
  phase: Running
  conditions: [{type: Ready, status: "True"}]
`, kind, ns, selectors)
}

// acmeDetector claims Deployments labelled acme=acme for a downstream pack
// whose controller name is not kgateway's, so its installs never compete for
// kgateway's Gateways.
type acmeDetector struct{}

func (acmeDetector) Name() string { return "acme" }
func (acmeDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "acme"})
}
func (acmeDetector) ControllerPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "acme"})
}
func (acmeDetector) ProxySelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "proxy"})
}
func (acmeDetector) Detect(d *appsv1.Deployment) (install.Install, bool) {
	return install.Install{Namespace: d.Namespace, Name: d.Name, Container: "acme", ControllerNames: []string{"example.com/acme"}}, true
}

// acmeRegistry adds the acme pack, which reads its scope like kgateway.
func acmeRegistry() *extension.Registry {
	return extension.New(extension.WithPack(extension.Pack{Name: "acme", Detectors: []install.Detector{acmeDetector{}},
		Impl: extension.Impl{Scope: install.NamespaceSelectorScope{}}}))
}

// installCases are the conformance fixtures of a competing install whose
// recorded scope is not, or is, usable as a whole (design §14.5, §14.10).
// kgateway-system's install is selected; detection meets its necessary conditions.
func installCases() []conformanceCase {
	pin := []string{"--install", "kgateway-system.kgateway"}
	// A valid selector over 256 bytes, which the manifest clips.
	var vals []string
	for i := range 61 {
		vals = append(vals, fmt.Sprintf(`"v%03d"`, i))
	}
	long := `[{"matchExpressions":[{"key":"team","operator":"In","values":[` + strings.Join(vals, ",") + `]}]}]`
	// 64 alternatives that match nothing, then the only one that matches; the manifest keeps 64.
	var alts []string
	for i := range 64 {
		alts = append(alts, fmt.Sprintf(`{"matchLabels":{"kubernetes.io/metadata.name":"none-%d"}}`, i))
	}
	or := "[" + strings.Join(append(alts, `{"matchLabels":{"kubernetes.io/metadata.name":"default"}}`), ",") + "]"
	competing := func(t *testing.T, b *kgwbundle.Bundle, ns, deployment string) kgwbundle.FoundInstall {
		t.Helper()
		found := installDetected(t, b)
		if len(found) != 2 || !foundInstall(t, found, "kgateway-system", "kgateway").Selected {
			t.Errorf("found %+v, want kgateway-system's selected and %s's", found, ns)
		}
		f := foundInstall(t, found, ns, deployment)
		if f.Selected || f.ScopeSource != kgwbundle.ScopeFromPod || f.Discovery.Mode != "selectors" || len(f.Pods) != 1 {
			t.Errorf("competing install %+v, want unselected with selectors read from its Pod", f)
		}
		return f
	}
	acme := func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
		cfg.Registry = acmeRegistry()
	}
	return []conformanceCase{
		{name: "install-selector-clipped", args: pin, yaml: competitor("kgateway", "kgw-clip", long), check: func(t *testing.T, b *kgwbundle.Bundle) {
			d := competing(t, b, "kgw-clip", "kgateway").Discovery
			if d.SelectorsClipped != 1 || len(d.Selectors) != 1 || len(d.Selectors[0]) != 256 || b.SelectorsWhole(d) {
				t.Errorf("discovery %+v, want one selector clipped to 256 bytes, not whole", d)
			}
		}},
		{name: "install-selector-omitted", args: pin, yaml: competitor("kgateway", "kgw-or", or), check: func(t *testing.T, b *kgwbundle.Bundle) {
			d := competing(t, b, "kgw-or", "kgateway").Discovery
			if d.SelectorsOmitted != 1 || len(d.Selectors) != 64 || slices.Contains(d.Selectors, "kubernetes.io/metadata.name=default") || b.SelectorsWhole(d) {
				t.Errorf("discovery %+v, want the only matching alternative omitted, not whole", d)
			}
		}},
		// Another controller name, so the overlap is no ambiguous ownership (KGWUI-009) to record.
		{name: "install-match-all-competitor", args: pin, yaml: competitor("acme", "acme-all", `[{}]`), prepare: acme, check: func(t *testing.T, b *kgwbundle.Bundle) {
			f := competing(t, b, "acme-all", "acme")
			if !slices.Equal(f.Discovery.Selectors, []string{kgwbundle.SelectorMatchAll}) || !b.SelectorsWhole(f.Discovery) ||
				!slices.Equal(f.ControllerNames, []string{"example.com/acme"}) || f.Detector != "acme" {
				t.Errorf("competing install %+v, want one match-all selector, whole, claiming example.com/acme", f)
			}
			want := []kgwbundle.WatchSelector{{Detector: "acme", Selector: "acme=acme"}, {Detector: "kgateway", Selector: "kgateway=kgateway"}}
			if d, _, _ := b.InstallDetection(); !slices.Equal(d.WatchSelectors, want) {
				t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
			}
		}},
	}
}

// TestInstallFixtures runs the install conformance cases' checks, which
// TestConformanceFixtures runs only when it writes the archives.
func TestInstallFixtures(t *testing.T) {
	for _, tc := range installCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, b := conformanceBundle(t, tc)
			noRecordedFindings(t, b)
			tc.check(t, b)
		})
	}
}
