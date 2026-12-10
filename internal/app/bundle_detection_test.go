package app

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/cache"
	"github.com/DuncanDoyle/snellius/pkg/engine"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/load"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

var detT0 = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

// acmeDetector claims Deployments labelled acme=controller for a second pack,
// with its own controller name; a set id makes Discover reject the install.
type acmeDetector struct{ id string }

func (acmeDetector) Name() string { return "acme" }
func (acmeDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "controller"})
}
func (acmeDetector) ControllerPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "controller"})
}
func (acmeDetector) ProxySelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"acme": "proxy"})
}
func (d acmeDetector) Detect(dep *appsv1.Deployment) (install.Install, bool) {
	return install.Install{Namespace: dep.Namespace, Name: dep.Name, CustomID: d.id, Container: "acme",
		ControllerNames: []string{"example.com/acme"}}, true
}

// acmeScope is a downstream scope provider: it watches namespaces labelled team=a.
type acmeScope struct{}

func (acmeScope) Name() string { return "acme-scope" }
func (acmeScope) Scope(install.Install) install.Scope {
	return install.Scope{Mode: install.ScopeSelectors, Selectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"team": "a"}}}}
}

// acmeRegistry is kgateway plus the acme pack with scope provider p.
func acmeRegistry(d acmeDetector, p install.ScopeProvider) *extension.Registry {
	return extension.New(extension.WithPack(extension.Pack{Name: "acme", Detectors: []install.Detector{d}, Impl: extension.Impl{Scope: p}}))
}

// kgwDep is a kgateway controller Deployment selecting app=<name>, with
// selectors as KGW_DISCOVERY_NAMESPACE_SELECTORS ("" sets none).
func kgwDep(ns, name, selectors string) *appsv1.Deployment {
	c := corev1.Container{Name: "kgateway", Image: "cr.kgateway.dev/kgateway-dev/kgateway:v2.5.0"}
	if selectors != "" {
		c.Env = []corev1.EnvVar{{Name: install.DiscoveryNamespaceSelectorsEnv, Value: selectors}}
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("uid-" + ns + "-" + name), Generation: 1,
			Labels: map[string]string{"kgateway": "kgateway", "app.kubernetes.io/component": "controller"}},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{c}}}},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1},
	}
}

// acmeDep is an acme controller Deployment selecting app=<name>.
func acmeDep(ns, name string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("uid-" + ns + "-" + name), Generation: 1,
			Labels: map[string]string{"acme": "controller"}},
		Spec:   appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}}},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1},
	}
}

// ctrlPod is a Pod of Deployment dep with extra labels; it runs dep's template.
func ctrlPod(dep *appsv1.Deployment, name, hash string, ready bool, extra map[string]string) *corev1.Pod {
	ls := map[string]string{"pod-template-hash": hash}
	for k, v := range dep.Spec.Selector.MatchLabels {
		ls[k] = v
	}
	for k, v := range extra {
		ls[k] = v
	}
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: dep.Namespace, Name: name, UID: types.UID("uid-" + name), Labels: ls},
		Spec:   dep.Spec.Template.Spec,
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}}}
}

// detectFixture builds a load.Result the way Load does, over a hand-made
// cluster: the loader holds the Pods some detector's watch selects, and
// Snellius's Discover and ResolveWith run with reg.
type detectFixture struct {
	reg        *extension.Registry
	namespaces map[string]map[string]string
	deps       []*appsv1.Deployment
	pods       []*corev1.Pod
	states     map[schema.GroupVersionResource]load.State
}

func (fx detectFixture) result(t *testing.T) (*extension.Registry, *load.Result) {
	t.Helper()
	reg := fx.reg
	if reg == nil {
		reg = extension.New()
	}
	snap := &cache.Snapshot{Objects: map[schema.GroupVersionResource][]*unstructured.Unstructured{}, Deployments: fx.deps}
	for name, ls := range fx.namespaces {
		snap.Namespaces = append(snap.Namespaces, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: ls}})
	}
	for _, p := range fx.pods {
		if slices.ContainsFunc(reg.Detectors, func(d install.Detector) bool { return d.ControllerPodSelector().Matches(labels.Set(p.Labels)) }) {
			snap.Pods = append(snap.Pods, p)
		}
	}
	dets := load.Detectors{}
	found, errs := install.Discover(snap, load.Recording(reg.Detectors, dets))
	m := &engine.Model{Snapshot: snap}
	for _, err := range errs {
		m.Rejected = append(m.Rejected, err.Error())
	}
	for _, r := range install.ResolveWith(found, func(i install.Install) (install.ScopeProvider, func(install.Install) install.Settings) {
		im := reg.ImplFor(i)
		return im.Scope, im.Settings
	}) {
		m.Installs = append(m.Installs, engine.InstallModel{Resolved: r})
	}
	inputs := map[schema.GroupVersionResource]load.Input{}
	for _, gvr := range []schema.GroupVersionResource{cache.NamespacesGVR, cache.DeploymentsGVR, cache.PodsGVR} {
		st, ok := fx.states[gvr]
		if !ok {
			st = load.StateOK
		}
		inputs[gvr] = load.Input{Resource: gvr.Resource, GVR: gvr, State: st}
	}
	return reg, &load.Result{Model: m, Inputs: inputs, Detectors: dets}
}

// facts runs detection and foundInstalls over fx's load, selecting with f.
func (fx detectFixture) facts(t *testing.T, f *Flags, late bool) (pb.Scope, *kgwbundle.Detection, []ib.FoundInstall) {
	t.Helper()
	reg, res := fx.result(t)
	det := detection(reg.Detectors, res, nil, late, kgwbundle.Observed{Start: detT0, End: detT0.Add(time.Second)})
	found := foundInstalls(reg, res)
	sc, _, _, _, err := resolveScope(f, false, late, res)
	if err != nil {
		t.Fatal(err)
	}
	markSelected(found, sc)
	return sc, det, found
}

// readFacts writes a bundle holding only these facts through the real writer
// and reads it back with kgwbundle.
func readFacts(t *testing.T, sc pb.Scope, det *kgwbundle.Detection, found []ib.FoundInstall) *kgwbundle.Bundle {
	t.Helper()
	lim, err := ib.DefaultLimits(ib.MinSize)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ib.NewSpool(t.TempDir(), lim.RAM, lim.MaxSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sp.Remove() })
	var buf bytes.Buffer
	now := func() time.Time { return detT0 }
	w := ib.NewWriter(ib.Stdout(&buf), sp, ib.DefaultName(detT0), lim, redact.Options{MaxSize: lim.MaxSize}, "", now)
	m := ib.Manifest{Start: detT0, Scope: sc, Detection: det, Found: found, Guarantees: []string{kgwbundle.GuaranteeInstallDetection}}
	if _, err := ib.Run(context.Background(), nil, pb.Env{Now: now}, w, m, ib.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := kgwbundle.Read(bytes.NewReader(buf.Bytes()), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// foundBy returns the found install namespace/deployment.
func foundBy(t *testing.T, found []kgwbundle.FoundInstall, ns, name string) kgwbundle.FoundInstall {
	t.Helper()
	i := slices.IndexFunc(found, func(f kgwbundle.FoundInstall) bool { return f.Namespace == ns && f.Deployment == name })
	if i < 0 {
		t.Fatalf("no found install %s/%s in %+v", ns, name, found)
	}
	return found[i]
}

// wantDetection reads b's install detection and fails unless its reason is want.
func wantDetection(t *testing.T, b *kgwbundle.Bundle, want kgwbundle.Reason) (*kgwbundle.Detection, []kgwbundle.FoundInstall) {
	t.Helper()
	d, found, reason := b.InstallDetection()
	if reason != want {
		t.Errorf("InstallDetection reason %q, want %q (detection %+v, found %+v)", reason, want, d, found)
	}
	return d, found
}

// TestFoundTwoInstalls: under --install, Found has both installs with their
// scopes and claims, and only the named one selected (design §14.6, Review
// Focus 4): disjoint scopes, overlapping scopes with other controller names,
// and overlapping scopes with the same names.
func TestFoundTwoInstalls(t *testing.T) {
	nss := map[string]map[string]string{"team-a": {"kubernetes.io/metadata.name": "team-a", "team": "a"}, "team-b": {"kubernetes.io/metadata.name": "team-b"}}
	byName := func(n string) string { return `[{"matchLabels":{"kubernetes.io/metadata.name":"` + n + `"}}]` }
	cases := []struct {
		name      string
		fx        detectFixture
		install   string
		other     [2]string // the competing install
		otherName string    // its controller name
		otherSel  []string  // its recorded selectors; nil for all namespaces
	}{
		{name: "disjoint", fx: detectFixture{namespaces: nss, deps: []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", byName("team-a")), kgwDep("kgw-b", "kgateway", byName("team-b"))}},
			install: "kgw-a.kgateway", other: [2]string{"kgw-b", "kgateway"}, otherName: install.UpstreamControllerName,
			otherSel: []string{"kubernetes.io/metadata.name=team-b"}},
		{name: "overlapping, other names", fx: detectFixture{reg: acmeRegistry(acmeDetector{}, nil), namespaces: nss,
			deps: []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", ""), acmeDep("acme-system", "acme")}},
			install: "kgw-a.kgateway", other: [2]string{"acme-system", "acme"}, otherName: "example.com/acme"},
		{name: "overlapping, same names", fx: detectFixture{namespaces: nss, deps: []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", ""), kgwDep("kgw-b", "kgateway", byName("team-a"))}},
			install: "kgw-a.kgateway", other: [2]string{"kgw-b", "kgateway"}, otherName: install.UpstreamControllerName,
			otherSel: []string{"kubernetes.io/metadata.name=team-a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc, det, found := tc.fx.facts(t, &Flags{Install: tc.install}, false)
			b := readFacts(t, sc, det, found)
			_, got := wantDetection(t, b, "")
			if len(got) != 2 {
				t.Fatalf("found %+v, want both installs", got)
			}
			sel := foundBy(t, got, "kgw-a", "kgateway")
			if !sel.Selected || sel.Generation != 1 || sel.UID == "" || sel.PodSelector != "app=kgateway" ||
				!slices.Equal(sel.ControllerNames, []string{install.UpstreamControllerName}) || sel.Detector != "kgateway" {
				t.Errorf("selected install %+v", sel)
			}
			o := foundBy(t, got, tc.other[0], tc.other[1])
			if o.Selected || !slices.Equal(o.ControllerNames, []string{tc.otherName}) || !b.SelectorsWhole(o.Discovery) ||
				!slices.Equal(o.Discovery.Selectors, tc.otherSel) {
				t.Errorf("competing install %+v, want unselected with claims %s and selectors %v, recorded whole", o, tc.otherName, tc.otherSel)
			}
			if len(b.Manifest().Scope.Installs) != 1 {
				t.Errorf("scope installs %+v, want only the selected one", b.Manifest().Scope.Installs)
			}
		})
	}
}

// TestDetectionIncomplete: each case fails a necessary condition, so no
// consumer may rule out a competitor; the facts are still recorded.
func TestDetectionIncomplete(t *testing.T) {
	two := []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", "")}
	cases := []struct {
		name   string
		fx     detectFixture
		late   bool
		status kgwbundle.DetectionStatus
		reason string
		want   kgwbundle.Reason
	}{
		{name: "rejected candidate", fx: detectFixture{reg: acmeRegistry(acmeDetector{id: "Not A Valid ID"}, nil), deps: append(two, acmeDep("acme-system", "acme"))},
			status: kgwbundle.DetectionComplete, want: kgwbundle.ReasonRejected},
		{name: "detector input failed", fx: detectFixture{deps: two, states: map[schema.GroupVersionResource]load.State{cache.PodsGVR: load.StateFailed}},
			status: kgwbundle.DetectionIncomplete, reason: kgwbundle.DetectionFailed, want: kgwbundle.ReasonDetectionIncomplete},
		{name: "install list denied", fx: detectFixture{states: map[schema.GroupVersionResource]load.State{cache.DeploymentsGVR: load.StateDenied, cache.PodsGVR: load.StateLoading}},
			status: kgwbundle.DetectionIncomplete, reason: kgwbundle.DetectionDenied, want: kgwbundle.ReasonDetectionIncomplete},
		{name: "still loading", fx: detectFixture{deps: two, states: map[schema.GroupVersionResource]load.State{cache.DeploymentsGVR: load.StateLoading}},
			status: kgwbundle.DetectionIncomplete, reason: kgwbundle.DetectionLoading, want: kgwbundle.ReasonDetectionIncomplete},
		{name: "cut by its deadline", fx: detectFixture{deps: two}, late: true,
			status: kgwbundle.DetectionIncomplete, reason: kgwbundle.DetectionLoading, want: kgwbundle.ReasonDetectionIncomplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc, det, found := tc.fx.facts(t, &Flags{}, tc.late)
			d, _ := wantDetection(t, readFacts(t, sc, det, found), tc.want)
			if d == nil || d.Status != tc.status || d.Reason != tc.reason || (d.Rejected == nil) != (tc.status != kgwbundle.DetectionComplete) {
				t.Errorf("detection %+v, want %s %q, a rejected count only when complete", d, tc.status, tc.reason)
			}
		})
	}
	// The rejected candidate is counted, never named: its error can quote cluster data.
	sc, det, found := cases[0].fx.facts(t, &Flags{}, false)
	if d, _ := wantDetection(t, readFacts(t, sc, det, found), kgwbundle.ReasonRejected); d == nil || *d.Rejected != 1 || len(found) != 1 {
		t.Errorf("detection %+v, found %+v; want one rejected and the kgateway install found", d, found)
	}

	// A failed load records why with no Found; complete with no install keeps an empty Found.
	for err, reason := range map[error]string{errDetectionTimeout: kgwbundle.DetectionLoading, errDetectionDenied: kgwbundle.DetectionDenied,
		errors.New("no route to host"): kgwbundle.DetectionFailed} {
		d, found := wantDetection(t, readFacts(t, pb.Scope{}, detection(extension.New().Detectors, nil, err, false, kgwbundle.Observed{}), nil),
			kgwbundle.ReasonDetectionIncomplete)
		if d == nil || d.Reason != reason || found != nil || d.Rejected != nil {
			t.Errorf("%v: detection %+v, found %+v; want %q and no Found", err, d, found, reason)
		}
	}
	sc, det, empty := detectFixture{}.facts(t, &Flags{}, false)
	if _, found := wantDetection(t, readFacts(t, sc, det, empty), ""); found == nil || len(found) != 0 {
		t.Errorf("found %+v, want present and empty", found)
	}
}

// TestFoundPodsAndScopeSource: the Pods the loader held and where each
// scope came from, as detection saw them (design §14.6).
func TestFoundPodsAndScopeSource(t *testing.T) {
	t.Run("mid-rollout", func(t *testing.T) {
		dep := kgwDep("kgw-a", "kgateway", "")
		dep.Generation = 2 // the new template is not yet observed
		ctl := map[string]string{"kgateway": "kgateway"}
		old := ctrlPod(dep, "kgateway-a-0", "aaa", true, ctl)
		old.DeletionTimestamp = &metav1.Time{Time: detT0}
		pods := []*corev1.Pod{old, ctrlPod(dep, "kgateway-a-1", "aaa", true, ctl), ctrlPod(dep, "kgateway-b-0", "bbb", false, ctl)}
		sc, det, found := detectFixture{deps: []*appsv1.Deployment{dep}, pods: pods}.facts(t, &Flags{}, false)
		_, got := wantDetection(t, readFacts(t, sc, det, found), "")
		f := foundBy(t, got, "kgw-a", "kgateway")
		want := []kgwbundle.FoundPod{
			{Name: "kgateway-a-0", UID: "uid-kgateway-a-0", PodTemplateHash: "aaa", Ready: true, Terminating: true},
			{Name: "kgateway-a-1", UID: "uid-kgateway-a-1", PodTemplateHash: "aaa", Ready: true},
			{Name: "kgateway-b-0", UID: "uid-kgateway-b-0", PodTemplateHash: "bbb"},
		}
		// Snellius reads the scope from the first Ready Pod, which is terminating here.
		if f.Generation != 2 || f.ObservedGeneration != 1 || !slices.Equal(f.Pods, want) || f.ScopeSource != kgwbundle.ScopeFromPod ||
			f.ScopePod == nil || *f.ScopePod != (kgwbundle.PodRef{Name: "kgateway-a-0", UID: "uid-kgateway-a-0"}) ||
			f.Discovery.Source != discoverySource+" on pod" {
			t.Errorf("found %+v", f)
		}
	})
	t.Run("pods outside every watch", func(t *testing.T) {
		dep := kgwDep("kgw-a", "kgateway", "")
		sc, det, found := detectFixture{deps: []*appsv1.Deployment{dep}, pods: []*corev1.Pod{ctrlPod(dep, "kgateway-0", "aaa", true, nil)}}.facts(t, &Flags{}, false)
		d, got := wantDetection(t, readFacts(t, sc, det, found), "")
		f := foundBy(t, got, "kgw-a", "kgateway")
		if len(f.Pods) != 0 || f.ScopeSource != kgwbundle.ScopeFromTemplate || f.PodSelector != "app=kgateway" {
			t.Errorf("found %+v, want no Pods and the template's scope", f)
		}
		if want := []kgwbundle.WatchSelector{{Detector: "kgateway", Selector: "kgateway=kgateway"}}; !slices.Equal(d.WatchSelectors, want) {
			t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
		}
	})
	t.Run("pod through another detector's watch", func(t *testing.T) {
		dep := acmeDep("acme-system", "acme")
		pod := ctrlPod(dep, "acme-0", "aaa", true, map[string]string{"kgateway": "kgateway"})
		sc, det, found := detectFixture{reg: acmeRegistry(acmeDetector{}, nil), deps: []*appsv1.Deployment{dep}, pods: []*corev1.Pod{pod}}.facts(t, &Flags{}, false)
		d, got := wantDetection(t, readFacts(t, sc, det, found), "")
		f := foundBy(t, got, "acme-system", "acme")
		if len(f.Pods) != 1 || f.Pods[0].UID != "uid-acme-0" || f.Detector != "acme" || f.ScopeSource != kgwbundle.ScopeAssumed {
			t.Errorf("found %+v, want acme-0 held for the acme install, scope assumed", f)
		}
		want := []kgwbundle.WatchSelector{{Detector: "acme", Selector: "acme=controller"}, {Detector: "kgateway", Selector: "kgateway=kgateway"}}
		if !slices.Equal(d.WatchSelectors, want) {
			t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
		}
	})
	t.Run("provider scope", func(t *testing.T) {
		nss := map[string]map[string]string{"team-a": {"team": "a"}, "team-b": nil}
		sc, det, found := detectFixture{reg: acmeRegistry(acmeDetector{}, acmeScope{}), namespaces: nss, deps: []*appsv1.Deployment{acmeDep("acme-system", "acme")}}.
			facts(t, &Flags{}, false)
		b := readFacts(t, sc, det, found)
		_, got := wantDetection(t, b, "")
		f := foundBy(t, got, "acme-system", "acme")
		if f.ScopeSource != kgwbundle.ScopeFromProvider || f.ScopeProvider != "acme-scope" || !slices.Equal(f.Discovery.Selectors, []string{"team=a"}) ||
			!slices.Equal(f.Discovery.Unwatched, []string{"team-b"}) || !b.SelectorsWhole(f.Discovery) {
			t.Errorf("found %+v, want the acme-scope provider's selectors", f)
		}
	})
}

// greedyDetector claims every Deployment labelled kgateway=kgateway, like
// kgateway's own detector, so two detectors match one Deployment.
type greedyDetector struct{ acmeDetector }

func (greedyDetector) Name() string { return "greedy" }
func (greedyDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"kgateway": "kgateway"})
}

// TestDetectorOfMatchesDiscover: when two detectors match one Deployment, the
// recorded detector is the one Snellius's Discover picked, in either order.
func TestDetectorOfMatchesDiscover(t *testing.T) {
	for _, greedyFirst := range []bool{true, false} {
		reg := extension.New(extension.WithPack(extension.Pack{Name: "greedy", Detectors: []install.Detector{greedyDetector{}}}))
		if !greedyFirst {
			reg.Detectors = []install.Detector{reg.Detectors[1], reg.Detectors[0]}
		}
		reg, res := detectFixture{reg: reg, deps: []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", "")}}.result(t)
		if len(res.Model.Installs) != 1 {
			t.Fatalf("installs %+v", res.Model.Installs)
		}
		// Discover's choice shows in the pack stamped on the install.
		want := map[string]string{"greedy": "greedy", "kgateway": "kgateway"}[res.Model.Installs[0].Resolved.Impl]
		if got := foundInstalls(reg, res)[0].Detector; got != want || (want == "greedy") != greedyFirst {
			t.Errorf("greedy first %v: detector %q, Discover picked %q", greedyFirst, got, want)
		}
	}
}

// TestFoundInstallID: each found install carries the ID detection resolved,
// a detector's custom ID or <namespace>.<name>.
func TestFoundInstallID(t *testing.T) {
	deps := []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", ""), acmeDep("acme-system", "acme")}
	sc, det, found := detectFixture{reg: acmeRegistry(acmeDetector{id: "acme-prod"}, nil), deps: deps}.facts(t, &Flags{}, false)
	_, got := wantDetection(t, readFacts(t, sc, det, found), "")
	for _, tc := range []struct{ ns, name, id string }{{"kgw-a", "kgateway", "kgw-a.kgateway"}, {"acme-system", "acme", "acme-prod"}} {
		if f := foundBy(t, got, tc.ns, tc.name); f.ID != tc.id {
			t.Errorf("%s/%s: ID %q, want %q", tc.ns, tc.name, f.ID, tc.id)
		}
	}
}

// copyingDetector claims Deployments labelled copy=me and returns an edited
// copy without that label, as Snellius permits.
type copyingDetector struct{ acmeDetector }

func (copyingDetector) Name() string { return "copying" }
func (copyingDetector) ControllerSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"copy": "me"})
}
func (copyingDetector) Detect(dep *appsv1.Deployment) (install.Install, bool) {
	c := dep.DeepCopy()
	delete(c.Labels, "copy")
	return install.Install{Namespace: dep.Namespace, Name: dep.Name, Deployment: c}, true
}

// TestDetectorOfEditedCopy: the recorded detector is the one whose Detect
// returned the install, though its copy no longer carries the claimed label.
func TestDetectorOfEditedCopy(t *testing.T) {
	reg := extension.New(extension.WithPack(extension.Pack{Name: "copying", Detectors: []install.Detector{copyingDetector{}}}))
	dep := acmeDep("copy-system", "copy")
	dep.Labels = map[string]string{"copy": "me"}
	reg, res := detectFixture{reg: reg, deps: []*appsv1.Deployment{dep}}.result(t)
	found := foundInstalls(reg, res)
	if len(found) != 1 || found[0].Detector != "copying" {
		t.Errorf("found %+v, want the copying detector", found)
	}
}

// tokenDetector is acme with a controller Pod selector whose label value
// looks like a credential.
type tokenDetector struct{ acmeDetector }

func (tokenDetector) ControllerPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{"api-token": "abcdef"})
}

// TestWatchSelectorMarked: a watch selector gets the pattern pass, like the
// found installs' selectors, in the archive kgwbundle reads.
func TestWatchSelectorMarked(t *testing.T) {
	reg := extension.New(extension.WithPack(extension.Pack{Name: "acme", Detectors: []install.Detector{tokenDetector{}}}))
	sc, det, found := detectFixture{reg: reg, deps: []*appsv1.Deployment{acmeDep("acme-system", "acme")}}.facts(t, &Flags{}, false)
	d, _ := wantDetection(t, readFacts(t, sc, det, found), "")
	want := []kgwbundle.WatchSelector{{Detector: "acme", Selector: "api-token=[redacted]"}, {Detector: "kgateway", Selector: "kgateway=kgateway"}}
	if !slices.Equal(d.WatchSelectors, want) {
		t.Errorf("watch selectors %+v, want %+v", d.WatchSelectors, want)
	}
	if det.WatchSelectors[0].Selector != "api-token=abcdef" {
		t.Errorf("the writer changed the caller's detection: %+v", det.WatchSelectors)
	}
}

// TestFoundSharedID: a downstream detector's custom ID equals another
// Deployment's default ID. Each found install keeps its own detector, the
// reader reads the ID as ambiguous, and --install with that ID is a usage
// error naming both Deployments.
func TestFoundSharedID(t *testing.T) {
	fx := detectFixture{reg: acmeRegistry(acmeDetector{id: "kgw-a.kgateway"}, nil),
		deps: []*appsv1.Deployment{kgwDep("kgw-a", "kgateway", ""), acmeDep("acme-system", "acme")}}
	sc, det, found := fx.facts(t, &Flags{}, false)
	_, got := wantDetection(t, readFacts(t, sc, det, found), kgwbundle.ReasonFoundAmbiguous)
	for _, tc := range []struct{ ns, name, detector string }{{"kgw-a", "kgateway", "kgateway"}, {"acme-system", "acme", "acme"}} {
		if f := foundBy(t, got, tc.ns, tc.name); f.ID != "kgw-a.kgateway" || f.Detector != tc.detector {
			t.Errorf("%s/%s: ID %q, detector %q; want kgw-a.kgateway, %q", tc.ns, tc.name, f.ID, f.Detector, tc.detector)
		}
	}
	_, res := fx.result(t)
	_, _, _, _, err := resolveScope(&Flags{Install: "kgw-a.kgateway"}, false, false, res)
	if err == nil || !strings.Contains(err.Error(), "kgw-a/kgateway") || !strings.Contains(err.Error(), "acme-system/acme") {
		t.Errorf("--install with a shared ID: %v, want a usage error naming both Deployments", err)
	}
}

// TestFoundIDRedacted: a custom install ID that matches a credential pattern
// gets the pattern pass, as the check report does, and the reader reads it
// as unusable.
func TestFoundIDRedacted(t *testing.T) {
	id := "sk-" + strings.Repeat("abcdefgh", 2)
	sc, det, found := detectFixture{reg: acmeRegistry(acmeDetector{id: id}, nil), deps: []*appsv1.Deployment{acmeDep("acme-system", "acme")}}.
		facts(t, &Flags{}, false)
	b := readFacts(t, sc, det, found)
	_, got := wantDetection(t, b, kgwbundle.ReasonFoundIDRedacted)
	if f := foundBy(t, got, "acme-system", "acme"); f.ID != "sk-"+kgwbundle.RedactionMarker {
		t.Errorf("ID %q, want sk-%s", f.ID, kgwbundle.RedactionMarker)
	}
	if found[0].ID != id {
		t.Errorf("the writer changed the caller's found install: %q", found[0].ID)
	}
}
