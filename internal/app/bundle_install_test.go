package app_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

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
	return controllerYAML(kind, ns, selectors, podSpec{name: kind + "-0", hash: "abc12", ready: true, watch: kind})
}

// podSpec is one Pod of controllerYAML.
type podSpec struct {
	name, hash string
	ready      bool
	// watch is the detector watch label key=key the Pod carries, if any.
	watch string
	// held adds a finalizer, so a delete leaves the Pod terminating.
	held bool
}

// controllerYAML is a controller Deployment kind in ns, labelled kind=kind,
// selecting app=ns, observed at generation 1, and its Pods. Each runs the
// template, with selectors as KGW_DISCOVERY_NAMESPACE_SELECTORS.
func controllerYAML(kind, ns, selectors string, pods ...podSpec) string {
	docs := []string{fmt.Sprintf(`apiVersion: apps/v1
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
status: {observedGeneration: 1}
`, kind, ns, selectors)}
	for _, p := range pods {
		labels, finalizers, ready := "", "[]", map[bool]string{true: "True", false: "False"}[p.ready]
		if p.watch != "" {
			labels = fmt.Sprintf(", %[1]s: %[1]s", p.watch)
		}
		if p.held {
			finalizers = "[example.com/hold]"
		}
		docs = append(docs, fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %[3]s
  namespace: %[2]s
  labels: {app: %[2]s, pod-template-hash: %[4]s%[5]s}
  finalizers: %[6]s
spec:
  containers:
    - name: %[1]s
      image: example.com/%[1]s:v2.5.0
      env: [{name: KGW_DISCOVERY_NAMESPACE_SELECTORS, value: '%[8]s'}]
status:
  phase: Running
  conditions: [{type: Ready, status: "%[7]s"}]
`, kind, ns, p.name, p.hash, labels, finalizers, ready, selectors))
	}
	return strings.Join(docs, "---\n")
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

// installCases are the install conformance fixtures of design §14.10: scopes
// usable as a whole or not (§14.5), and the detection facts (§14.6). Most
// select kgateway-system's install with --install.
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
		// Two installs each watching one namespace; --install selects kgw-a. The
		// fixture's routes carry no status, which the recorded report flags.
		{name: "install-disjoint", fixtures: []string{twoInstalls}, pods: []string{}, args: []string{"--install", "kgw-a.kgateway"},
			findings: []string{"KGWUI-004", "KGWUI-004", "KGWUI-003", "KGWUI-003", "KGWUI-003"},
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				found := installDetected(t, b)
				for ns, sel := range map[string]bool{"kgw-a": true, "kgw-b": false} {
					f := foundInstall(t, found, ns, "kgateway")
					team := "kubernetes.io/metadata.name=team-" + strings.TrimPrefix(ns, "kgw-")
					if f.Selected != sel || !slices.Equal(f.Discovery.Selectors, []string{team}) || !b.SelectorsWhole(f.Discovery) ||
						!slices.Equal(f.ControllerNames, []string{install.UpstreamControllerName}) {
						t.Errorf("found %+v, want selected %v, scope %s whole, claiming kgateway's name", f, sel, team)
					}
				}
			}},
		// Both watch kgateway-system, where the Gateway is; the competitor claims another controller name.
		{name: "install-overlap-other-names", args: pin, yaml: competitor("acme", "acme-gw", byName("kgateway-system")), prepare: acme,
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				f := competing(t, b, "acme-gw", "acme")
				if !slices.Equal(f.Discovery.Selectors, []string{"kubernetes.io/metadata.name=kgateway-system"}) || !b.SelectorsWhole(f.Discovery) ||
					!slices.Equal(f.ControllerNames, []string{"example.com/acme"}) {
					t.Errorf("competing install %+v, want kgateway-system watched, whole, claiming example.com/acme", f)
				}
				sel := foundInstall(t, installDetected(t, b), "kgateway-system", "kgateway")
				if !sel.Selected || !b.SelectorsWhole(sel.Discovery) || !slices.Equal(sel.ControllerNames, []string{install.UpstreamControllerName}) {
					t.Errorf("selected install %+v, want selected, whole, claiming kgateway's name", sel)
				}
			}},
		// The same overlap with kgateway's controller name: both installs claim
		// the Gateway's class, which the recorded report flags as KGWUI-009.
		{name: "install-overlap-same-names", args: pin, yaml: competitor("kgateway", "kgw-dup", byName("kgateway-system")),
			findings: []string{"KGWUI-009"}, check: func(t *testing.T, b *kgwbundle.Bundle) {
				f := competing(t, b, "kgw-dup", "kgateway")
				sel := foundInstall(t, installDetected(t, b), "kgateway-system", "kgateway")
				if !slices.Equal(f.ControllerNames, sel.ControllerNames) || !b.SelectorsWhole(f.Discovery) || !b.SelectorsWhole(sel.Discovery) {
					t.Errorf("installs %+v and %+v, want the same claims and whole scopes", sel, f)
				}
			}},
		{name: "install-rejected-candidate", args: pin, yaml: controllerYAML("reject", "reject-sys", byName("none")),
			prepare: func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
				cfg.Registry = extension.New(extension.WithPack(extension.Pack{Name: "reject", Detectors: []install.Detector{rejectingDetector{}}}))
			}, check: func(t *testing.T, b *kgwbundle.Bundle) {
				d, found, reason := b.InstallDetection()
				if reason != kgwbundle.ReasonRejected || d.Status != kgwbundle.DetectionComplete || d.Rejected == nil || *d.Rejected != 1 ||
					len(found) != 1 || found[0].Namespace != "kgateway-system" {
					t.Errorf("InstallDetection %q, detection %+v, found %+v; want one rejected, kgateway-system found", reason, d, found)
				}
			}},
		// The detector's Pod list fails, so detection did not see every controller
		// Pod; the recorded report notes the input (KGWUI-008, info).
		{name: "install-input-unavailable", args: pin, findings: []string{"KGWUI-008", "KGWUI-008", "KGWUI-008"},
			prepare: func(_ *testing.T, env *testenv.Env, _ *app.BundleTestHooks, _ *app.Config) {
				env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: "kgateway=kgateway"},
					testenv.Action{Status: http.StatusInternalServerError})
			}, check: func(t *testing.T, b *kgwbundle.Bundle) {
				d, _, reason := b.InstallDetection()
				if reason != kgwbundle.ReasonDetectionIncomplete || d.Status != kgwbundle.DetectionIncomplete || d.Reason != kgwbundle.DetectionFailed || d.Rejected != nil {
					t.Errorf("InstallDetection %q, detection %+v; want incomplete, failed, no rejected count", reason, d)
				}
			}},
		// Generation 2 not yet observed: old Pods (one terminating) and a new one not Ready.
		{name: "install-mid-rollout", args: pin, yaml: controllerYAML("kgateway", "kgw-roll", byName("none"),
			podSpec{name: "kgateway-a-0", hash: "aaa", ready: true, watch: "kgateway", held: true},
			podSpec{name: "kgateway-a-1", hash: "aaa", ready: true, watch: "kgateway"},
			podSpec{name: "kgateway-b-0", hash: "bbb", watch: "kgateway"}),
			prepare: func(t *testing.T, env *testenv.Env, _ *app.BundleTestHooks, _ *app.Config) {
				rollout(t, env, "kgw-roll", "kgateway", "kgateway-a-0")
			},
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				f := foundInstall(t, installDetected(t, b), "kgw-roll", "kgateway")
				want := []kgwbundle.FoundPod{{Name: "kgateway-a-0", PodTemplateHash: "aaa", Ready: true, Terminating: true},
					{Name: "kgateway-a-1", PodTemplateHash: "aaa", Ready: true}, {Name: "kgateway-b-0", PodTemplateHash: "bbb"}}
				got := slices.Clone(f.Pods)
				for i := range got {
					if got[i].UID == "" {
						t.Errorf("pod %+v has no UID", got[i])
					}
					got[i].UID = ""
				}
				if f.Generation != 2 || f.ObservedGeneration != 1 || !slices.Equal(got, want) || f.ScopeSource != kgwbundle.ScopeFromPod ||
					f.ScopePod == nil || !slices.ContainsFunc(f.Pods, func(p kgwbundle.FoundPod) bool { return p.Name == f.ScopePod.Name && p.UID == f.ScopePod.UID }) {
					t.Errorf("found %+v, want generation 2 observed 1, Pods %+v, scope from one of them", f, want)
				}
			}},
		// The Pod lacks kgateway's watch label: detection holds no Pod and reads the template.
		{name: "install-pods-outside-watch", args: pin, yaml: controllerYAML("kgateway", "kgw-unwatched", byName("none"),
			podSpec{name: "kgateway-0", hash: "aaa", ready: true}), check: func(t *testing.T, b *kgwbundle.Bundle) {
			f := foundInstall(t, installDetected(t, b), "kgw-unwatched", "kgateway")
			if len(f.Pods) != 0 || f.ScopeSource != kgwbundle.ScopeFromTemplate || f.PodSelector != "app=kgw-unwatched" {
				t.Errorf("found %+v, want no Pods, the template's scope and the Pod selector", f)
			}
			want := []kgwbundle.WatchSelector{{Detector: "kgateway", Selector: "kgateway=kgateway"}}
			if d, _, _ := b.InstallDetection(); !slices.Equal(d.WatchSelectors, want) {
				t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
			}
		}},
		// An acme Pod outside acme's watch but inside kgateway's: held, and attributed to acme's install.
		{name: "install-pod-other-watch", args: pin, yaml: controllerYAML("acme", "acme-other", byName("none"),
			podSpec{name: "acme-0", hash: "aaa", ready: true, watch: "kgateway"}), prepare: acme,
			check: func(t *testing.T, b *kgwbundle.Bundle) {
				f := foundInstall(t, installDetected(t, b), "acme-other", "acme")
				if len(f.Pods) != 1 || f.Pods[0].Name != "acme-0" || f.Detector != "acme" {
					t.Errorf("found %+v, want acme-0 held for the acme install", f)
				}
				want := []kgwbundle.WatchSelector{{Detector: "acme", Selector: "acme=acme"}, {Detector: "kgateway", Selector: "kgateway=kgateway"}}
				if d, _, _ := b.InstallDetection(); !slices.Equal(d.WatchSelectors, want) {
					t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
				}
			}},
		{name: "install-provider-scope", args: pin, yaml: controllerYAML("acme", "acme-prov", byName("none"),
			podSpec{name: "acme-0", hash: "aaa", ready: true, watch: "acme"}),
			prepare: func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
				cfg.Registry = extension.New(extension.WithPack(extension.Pack{Name: "acme", Detectors: []install.Detector{acmeDetector{}},
					Impl: extension.Impl{Scope: teamScope{}}}))
			}, check: func(t *testing.T, b *kgwbundle.Bundle) {
				f := foundInstall(t, installDetected(t, b), "acme-prov", "acme")
				if f.ScopeSource != kgwbundle.ScopeFromProvider || f.ScopeProvider != "team-scope" ||
					!slices.Equal(f.Discovery.Selectors, []string{"team=a"}) || !b.SelectorsWhole(f.Discovery) {
					t.Errorf("found %+v, want team-scope's selectors, whole", f)
				}
			}},
	}
}

// byName is a KGW_DISCOVERY_NAMESPACE_SELECTORS value that watches namespace ns.
func byName(ns string) string {
	return `[{"matchLabels":{"kubernetes.io/metadata.name":"` + ns + `"}}]`
}

// rejectingDetector claims Deployments labelled reject=reject with an ID
// Snellius refuses, so detection rejects the candidate.
type rejectingDetector struct{ acmeDetector }

func (rejectingDetector) Name() string { return "reject" }
func (rejectingDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"reject": "reject"})
}
func (rejectingDetector) ControllerPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"reject": "reject"})
}
func (rejectingDetector) Detect(d *appsv1.Deployment) (install.Install, bool) {
	return install.Install{Namespace: d.Namespace, Name: d.Name, CustomID: "Not A Valid ID", Container: "reject"}, true
}

// teamScope is a downstream scope provider that watches namespaces labelled team=a.
type teamScope struct{}

func (teamScope) Name() string { return "team-scope" }
func (teamScope) Scope(install.Install) install.Scope {
	return install.Scope{Mode: install.ScopeSelectors, Selectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"team": "a"}}}}
}

// rollout moves Deployment ns/name to generation 2, which no controller
// observes, and deletes the Pod held by a finalizer so it stays terminating.
func rollout(t *testing.T, env *testenv.Env, ns, name, held string) {
	t.Helper()
	kube, err := kubernetes.NewForConfig(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	patch := []byte(`{"spec":{"template":{"metadata":{"annotations":{"rollout":"2"}}}}}`)
	if _, err := kube.AppsV1().Deployments(ns).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	pods := kube.CoreV1().Pods(ns)
	t.Cleanup(func() {
		_, _ = pods.Patch(context.Background(), held, types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
	})
	if err := pods.Delete(ctx, held, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
}

// TestInstallFixtures runs the install conformance cases' checks, which
// TestConformanceFixtures runs only when it writes the archives.
func TestInstallFixtures(t *testing.T) {
	for _, tc := range installCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, b := conformanceBundle(t, tc)
			recordedFindings(t, b, tc.findings)
			tc.check(t, b)
		})
	}
}

// TestDetectionSlowEndpoints: a slow EndpointSlices list, well inside
// --timeout, never makes detection late: no timeout item, warning or loading reason.
func TestDetectionSlowEndpoints(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{healthyFixture}})
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "endpointslices.discovery.k8s.io"},
		testenv.Action{Delay: 2 * time.Second})
	b, r := readBundle(t, env, nil, "--timeout", "2m")
	d, _, reason := b.InstallDetection()
	if reason != "" || d.Status != kgwbundle.DetectionComplete {
		t.Errorf("InstallDetection %q, detection %+v; want usable and complete", reason, d)
	}
	if rs := b.Records("inventory/detection"); len(rs) != 0 {
		t.Errorf("detection records %+v, want none", rs)
	}
	if strings.Contains(r.stderr, "install detection timed out") {
		t.Errorf("stderr %q warns of a detection timeout", r.stderr)
	}
}

// TestDetectionEndpointsPastDeadline: the cluster-wide EndpointSlices list
// outlasts the detection deadline while Deployments and Pods load. Detection
// does not read endpoints, so it is complete; the check report, whose own load
// meets the same slow list, records the endpoint input as not loaded.
func TestDetectionEndpointsPastDeadline(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{healthyFixture}})
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "endpointslices.discovery.k8s.io",
		Path: "/apis/discovery.k8s.io/v1/endpointslices"}, testenv.Action{Delay: time.Minute})
	b, r := readBundle(t, env, nil, "--request-timeout", "3s", "--timeout", "2m")
	d, _, reason := b.InstallDetection()
	if reason != "" || d.Status != kgwbundle.DetectionComplete {
		t.Errorf("InstallDetection %q, detection %+v; want usable and complete", reason, d)
	}
	if rs := b.Records("inventory/detection"); len(rs) != 0 {
		t.Errorf("detection records %+v, want none", rs)
	}
	if strings.Contains(r.stderr, "install detection timed out") {
		t.Errorf("stderr %q warns of a detection timeout", r.stderr)
	}
	rep, _, creason := kgwbundle.DecodeCheck(b)
	if creason != "" || rep.Incomplete == 0 || !bytes.Contains(rep.Item, []byte("endpointslices")) {
		t.Errorf("check report %q, incomplete %d, item %s; want endpointslices not loaded", creason, rep.Incomplete, rep.Item)
	}
}

// TestDetectionEndpointsHeld: a cluster-wide EndpointSlices list that never
// answers leaves a short --timeout to the collectors. They write cluster data and
// detection is complete; check, which waits for endpoints, records its own timeout.
func TestDetectionEndpointsHeld(t *testing.T) {
	env := newEnv(t, testenv.Options{Fixtures: []string{healthyFixture}})
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "endpointslices.discovery.k8s.io",
		Path: "/apis/discovery.k8s.io/v1/endpointslices"}, testenv.Action{Until: hold})
	// --request-timeout bounds detection too; at --timeout, an endpoint wait would use the whole budget.
	b, r := readBundle(t, env, nil, "--timeout", "20s", "--request-timeout", "20s")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	d, _, reason := b.InstallDetection()
	if reason != "" || d.Status != kgwbundle.DetectionComplete {
		t.Errorf("InstallDetection %q, detection %+v; want usable and complete", reason, d)
	}
	if rs := b.Records("inventory/detection"); len(rs) != 0 {
		t.Errorf("detection records %+v, want none", rs)
	}
	lists, _ := b.Lists()
	if !slices.ContainsFunc(lists, func(l kgwbundle.List) bool {
		_, reason := b.ProveList(l.Outcome.ID)
		return l.Outcome.Resource == "gateways" && reason == ""
	}) {
		t.Errorf("lists %+v, want a proven gateways list", lists)
	}
	for name, want := range map[string]kgwbundle.CollectorStatus{"resources": kgwbundle.CollectorOK, "check": kgwbundle.CollectorTimeout} {
		if !slices.ContainsFunc(b.Collectors(), func(c kgwbundle.CollectorEntry) bool { return c.Name == name && c.Status == want }) {
			t.Errorf("collectors %+v, want %s %s", b.Collectors(), name, want)
		}
	}
}

// sharedIDDetector is acmeDetector whose installs take kgateway-system's
// default ID, as a downstream detector's custom ID can.
type sharedIDDetector struct{ acmeDetector }

func (sharedIDDetector) Detect(d *appsv1.Deployment) (install.Install, bool) {
	in, ok := acmeDetector{}.Detect(d)
	in.CustomID = "kgateway-system.kgateway"
	return in, ok
}

// TestInstallSharedIDUsageError: when two installs share the --install ID,
// check and bundle both fail with the same usage error naming each Deployment.
func TestInstallSharedIDUsageError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme.yaml")
	if err := os.WriteFile(path, []byte(competitor("acme", "acme-dup", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, testenv.Options{Fixtures: []string{healthyFixture, path}})
	reg := extension.New(extension.WithPack(extension.Pack{Name: "acme", Detectors: []install.Detector{sharedIDDetector{}}}))
	const want = `--install "kgateway-system.kgateway" matches more than one install: acme-dup/acme, kgateway-system/kgateway`
	for name, r := range map[string]result{
		"check":  runCheck(t, env, reg, fastHooks(metricsScraper{}), "check", "--install", "kgateway-system.kgateway"),
		"bundle": runBundleWith(t, env.Kubeconfig, reg, app.BundleTestHooks{Check: fastHooks(metricsScraper{})}, "-o", "-", "--install", "kgateway-system.kgateway"),
	} {
		if r.code != 2 || !strings.Contains(r.stderr, want) {
			t.Errorf("%s: exit %d, stderr %q; want 2 and %q", name, r.code, r.stderr, want)
		}
	}
}
