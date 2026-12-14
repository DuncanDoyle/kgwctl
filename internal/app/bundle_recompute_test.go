package app_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/cache"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	"github.com/DuncanDoyle/snellius/pkg/offline"
	"github.com/DuncanDoyle/snellius/pkg/process"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/bundletest"
	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

// Modules a check report's producer can name.
const (
	stockModule      = "github.com/DuncanDoyle/kgwctl"
	downstreamModule = "example.test/vendorctl"
)

// Codes of the two branches 4c.4 evaluates offline.
const (
	code005 = "KGWUI-005"
	code021 = "KGWUI-021"
)

// buildOf is a build of module with a Snellius dependency; test binaries carry no module deps.
func buildOf(module string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: module},
			Deps: []*debug.Module{{Path: "github.com/DuncanDoyle/snellius", Version: "v0.10.0"}}}, true
	}
}

// recapture is one writer-produced capture for the offline recompute.
type recapture struct {
	// reg is the build's registry; nil is the stock registry with fake proxy stats.
	reg    *extension.Registry
	custom bool
	// module is the build's main module; empty is the stock module.
	module string
	// beforeCheck runs once, just before the check collector starts.
	beforeCheck func(t *testing.T)
	args        []string
}

// capture runs bundle on env with one collector worker, so every member
// before check in registration order (workloads/, install/) is written
// before beforeCheck runs. It returns the archive.
func (c recapture) capture(t *testing.T, env *testenv.Env) []byte {
	t.Helper()
	reg := c.reg
	if reg == nil {
		reg = statsRegistry(fakeStats{})
	}
	h := fastHooks(metricsScraper{})
	h.BuildInfo = buildOf(cmp.Or(c.module, stockModule))
	hooks := app.BundleTestHooks{Now: func() time.Time { return bundleNow }, Check: h, Workers: 1}
	if c.beforeCheck != nil {
		var once sync.Once
		hooks.BeforeCollector = func(name string) {
			if name == "check" {
				once.Do(func() { c.beforeCheck(t) })
			}
		}
	}
	var out, errb bytes.Buffer
	cfg := app.Config{Registry: reg, CustomRegistry: c.custom, Build: testBuild, Out: &out, Err: &errb, Now: testNow}
	args := append([]string{"--kubeconfig", env.Kubeconfig, "bundle", "-o", "-", "--skip", "version"}, c.args...)
	if code := run(app.NewRootWithBundleHooks(cfg, hooks), args...); code != 0 {
		t.Fatalf("bundle exit %d, stderr %q", code, errb.String())
	}
	return out.Bytes()
}

// controllerDeployments returns the clientset's Deployments of kgateway-system.
func controllerDeployments(t *testing.T, env *testenv.Env) func() deploymentsClient {
	t.Helper()
	kube, err := kubernetes.NewForConfig(env.Admin)
	if err != nil {
		t.Fatal(err)
	}
	return func() deploymentsClient { return kube.AppsV1().Deployments("kgateway-system") }
}

type deploymentsClient interface {
	Get(ctx context.Context, name string, o metav1.GetOptions) (*appsv1.Deployment, error)
	Create(ctx context.Context, d *appsv1.Deployment, o metav1.CreateOptions) (*appsv1.Deployment, error)
	UpdateStatus(ctx context.Context, d *appsv1.Deployment, o metav1.UpdateOptions) (*appsv1.Deployment, error)
	Delete(ctx context.Context, name string, o metav1.DeleteOptions) error
}

// setReady writes the controller Deployment's /status with ready replicas
// or none; its generation and UID stay the same.
func setReady(t *testing.T, env *testenv.Env, ready bool) {
	t.Helper()
	deps := controllerDeployments(t, env)()
	d, err := deps.Get(context.Background(), "kgateway", metav1.GetOptions{})
	if err != nil {
		t.Error(err)
		return
	}
	n := int32(0)
	if ready {
		n = 1
	}
	d.Status.ReadyReplicas, d.Status.AvailableReplicas, d.Status.UnavailableReplicas = n, n, 1-n
	if _, err := deps.UpdateStatus(context.Background(), d, metav1.UpdateOptions{}); err != nil {
		t.Error(err)
	}
}

// replaceNotReady deletes the controller Deployment and creates one of the
// same name, with a new UID, whose status has no ready replica.
func replaceNotReady(t *testing.T, env *testenv.Env) {
	t.Helper()
	deps := controllerDeployments(t, env)()
	ctx := context.Background()
	old, err := deps.Get(ctx, "kgateway", metav1.GetOptions{})
	if err != nil {
		t.Error(err)
		return
	}
	if err := deps.Delete(ctx, "kgateway", metav1.DeleteOptions{}); err != nil {
		t.Error(err)
		return
	}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: old.Name, Namespace: old.Namespace, Labels: old.Labels}, Spec: old.Spec}
	created, err := deps.Create(ctx, d, metav1.CreateOptions{})
	if err != nil {
		t.Error(err)
		return
	}
	created.Status = appsv1.DeploymentStatus{ObservedGeneration: created.Generation, Replicas: 1, UpdatedReplicas: 1, UnavailableReplicas: 1}
	if _, err := deps.UpdateStatus(ctx, created, metav1.UpdateOptions{}); err != nil {
		t.Error(err)
	}
}

// archivedController is the controller Deployment as one archived copy has it.
type archivedController struct {
	UID, ResourceVersion string
	Ready                int32
}

// archivedControllers reads the controller copies in install/ and workloads/.
func archivedControllers(t *testing.T, archive []byte) (inst, workload archivedController) {
	t.Helper()
	a := bundletest.Extract(t, bytes.NewReader(archive))
	type obj struct {
		Metadata struct {
			Name            string `json:"name"`
			UID             string `json:"uid"`
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
		Status struct {
			ReadyReplicas int32 `json:"readyReplicas"`
		} `json:"status"`
	}
	of := func(o obj) archivedController {
		return archivedController{o.Metadata.UID, o.Metadata.ResourceVersion, o.Status.ReadyReplicas}
	}
	data, ok := a.File("install/kgateway-system/kgateway.yaml")
	var one obj
	if !ok || yaml.Unmarshal(data, &one) != nil {
		t.Fatalf("install copy: present %v", ok)
	}
	data, ok = a.File("workloads/kgateway-system/deployments.yaml")
	var list struct{ Items []obj }
	if !ok || yaml.Unmarshal(data, &list) != nil {
		t.Fatalf("workloads copy: present %v", ok)
	}
	for _, o := range list.Items {
		if o.Metadata.Name == "kgateway" {
			return of(one), of(o)
		}
	}
	t.Fatal("workloads/ has no kgateway Deployment")
	return
}

// readCheck reads the recorded report of archive through kgwbundle.
func readCheck(t *testing.T, archive []byte) kgwbundle.CheckReport {
	t.Helper()
	b, err := kgwbundle.Read(bytes.NewReader(archive), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rep, _, reason := kgwbundle.DecodeCheck(b)
	if reason != "" {
		t.Fatalf("recorded report: %s", reason)
	}
	return rep
}

// recordedOf returns the one recorded finding with code, and its install.
func recordedOf(t *testing.T, rep kgwbundle.CheckReport, code string) (kgwbundle.RecordedFinding, kgwbundle.CheckInstall) {
	t.Helper()
	var fs []kgwbundle.RecordedFinding
	var ins []kgwbundle.CheckInstall
	for _, in := range rep.Installs {
		for _, f := range in.Findings {
			if f.Code == code {
				fs, ins = append(fs, f), append(ins, in)
			}
		}
	}
	if len(fs) != 1 {
		t.Fatalf("%d recorded %s findings, want 1", len(fs), code)
	}
	return fs[0], ins[0]
}

// differencesOf returns the differences whose recorded or recomputed side has code.
func differencesOf(a bundleview.Analysis, code string) []bundleview.Difference {
	var out []bundleview.Difference
	for _, d := range a.Differences {
		if d.Recorded != nil && d.Recorded.Code == code || d.Recomputed != nil && d.Recorded == nil && d.Recomputed.Code == code {
			out = append(out, d)
		}
	}
	return out
}

// oneDifference fails unless a has exactly one difference for code, of class
// and reason, and returns it.
func oneDifference(t *testing.T, a bundleview.Analysis, code string, class offline.DiffClass, reason string) bundleview.Difference {
	t.Helper()
	ds := differencesOf(a, code)
	if len(ds) != 1 || ds[0].Class != string(class) || ds[0].Reason != reason {
		t.Fatalf("%s differences %+v, want one %s with reason %q", code, ds, class, reason)
	}
	return ds[0]
}

// branchStates maps each evaluated branch of install id to its state and reason.
func branchStates(a bundleview.Analysis, id string) map[bundleview.Branch][2]string {
	out := map[bundleview.Branch][2]string{}
	for _, in := range a.Recomputed.Installs {
		if in.Install != id {
			continue
		}
		for _, b := range in.Branches {
			key := bundleview.Branch{Check: b.Check, Branch: b.Branch}
			if slices.Contains(bundleview.EvaluatedBranches, key) {
				out[key] = [2]string{b.State, b.Reason}
			}
		}
	}
	return out
}

// wantBranches fails unless both evaluated branches of id have state, with reason containing why.
func wantBranches(t *testing.T, a bundleview.Analysis, id, state, why string) {
	t.Helper()
	got := branchStates(a, id)
	for _, b := range bundleview.EvaluatedBranches {
		if s := got[b]; s[0] != state || !strings.Contains(s[1], why) {
			t.Errorf("%s %s/%s = %v, want %s with reason containing %q", id, b.Check, b.Branch, s, state, why)
		}
	}
}

// offlineGaps are a's gaps of kind offline, by subject.
func offlineGaps(a bundleview.Analysis) map[string]bundleview.Gap {
	out := map[string]bundleview.Gap{}
	for _, g := range a.Coverage.Gaps {
		if g.Kind == bundleview.GapOffline {
			out[g.Subject] = g
		}
	}
	return out
}

// recomputedCodes are the codes of every recomputed finding.
func recomputedCodes(a bundleview.Analysis) []string {
	var out []string
	for _, in := range a.Recomputed.Installs {
		for _, f := range in.Findings {
			out = append(out, f.Code)
		}
	}
	return out
}

const controllerID = "kgateway-system.kgateway"

// TestRecomputeCleared005: the controller is not Ready only for the live
// check (design §15.10, O12). The archived copies show it Ready, the stock
// report records 005 on the same object, and analyze clears it offline; the
// recorded finding still counts, so the exit is 1.
func TestRecomputeCleared005(t *testing.T) {
	env := checkEnv(t, checkInstall, checkController)
	archive := recapture{beforeCheck: func(t *testing.T) { setReady(t, env, false) }}.capture(t, env)

	inst, wl := archivedControllers(t, archive)
	if inst != wl || inst.Ready != 1 || inst.UID == "" {
		t.Fatalf("archived copies install %+v, workloads %+v; want the same Ready object", inst, wl)
	}
	rep := readCheck(t, archive)
	f, in := recordedOf(t, rep, code005)
	if f.CompareState != kgwbundle.ComparePresent || in.UID != inst.UID {
		t.Fatalf("recorded 005 compare %s, install uid %q; want present and %q", f.CompareState, in.UID, inst.UID)
	}

	code, a, stderr := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	d := oneDifference(t, a, code005, offline.ClearedOffline, "")
	if d.Key != f.CompareKey {
		t.Errorf("cleared key %q, want the recorded %q", d.Key, f.CompareKey)
	}
	wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
	if code != 1 || len(offlineGaps(a)) != 0 {
		t.Errorf("exit %d, offline gaps %v; want 1 and none; stderr %q", code, offlineGaps(a), stderr)
	}
}

// TestRecomputeReplaced005: the controller is replaced by a same-name
// Deployment that is not Ready before the live check. The recorded 005 has
// the same key, but its install UID is the new object's, so analyze never
// clears it (design §15.2 step 4).
func TestRecomputeReplaced005(t *testing.T) {
	env := checkEnv(t, checkInstall, checkController)
	archive := recapture{beforeCheck: func(t *testing.T) { replaceNotReady(t, env) }}.capture(t, env)

	inst, wl := archivedControllers(t, archive)
	if inst != wl || inst.Ready != 1 {
		t.Fatalf("archived copies install %+v, workloads %+v; want the same Ready object", inst, wl)
	}
	f, in := recordedOf(t, readCheck(t, archive), code005)
	if f.CompareState != kgwbundle.ComparePresent || in.UID == inst.UID || in.UID == "" || in.UID == kgwbundle.Unknown {
		t.Fatalf("recorded 005 compare %s, install uid %q; want present and another UID than %q", f.CompareState, in.UID, inst.UID)
	}

	code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	d := oneDifference(t, a, code005, offline.UndecidedOffline, bundleview.ReasonSubjectNotSame)
	if d.Key != f.CompareKey {
		t.Errorf("key %q, want the recorded %q", d.Key, f.CompareKey)
	}
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// TestRecomputeNew005: the reverse of the cleared case. The controller is
// Ready only for the live check, so the valid report has no 005 and the
// offline run decides one from the archive: new-offline, exit 1.
func TestRecomputeNew005(t *testing.T) {
	env := checkEnv(t, checkInstall, checkControllerDown)
	archive := recapture{beforeCheck: func(t *testing.T) { setReady(t, env, true) }}.capture(t, env)

	if inst, wl := archivedControllers(t, archive); inst != wl || inst.Ready != 0 {
		t.Fatalf("archived copies install %+v, workloads %+v; want the same object, not Ready", inst, wl)
	}
	rep := readCheck(t, archive)
	for _, in := range rep.Installs {
		for _, f := range in.Findings {
			if f.Code == code005 {
				t.Fatalf("the recorded report has %s", code005)
			}
		}
	}
	code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	d := oneDifference(t, a, code005, offline.NewOffline, "")
	if d.Recomputed == nil || d.Recomputed.Severity != "error" || d.Recomputed.Compare == nil || d.Key != d.Recomputed.Compare.Key {
		t.Errorf("new-offline %+v, want the recomputed error with its key", d)
	}
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// stuckProcess is the stock process source, except that the controller's
// rollout always reads stuck past its deadline.
type stuckProcess struct{ process.Kube }

func (p stuckProcess) Controller(in install.Resolved, snap *cache.Snapshot) process.Set {
	s := p.Kube.Controller(in, snap)
	s.Rollout = &process.Rollout{Reason: "ProgressDeadlineExceeded"}
	return s
}

// TestRecompute021Downstream: a downstream build with the stock detector and
// a custom process source records the controller 021, while the archived
// Deployment is Ready and progressing. The stock run decides 021 clean, but
// the report is not the stock build's, so nothing clears: undecided-offline,
// reason producer not stock, exit 1 from the recorded warning.
func TestRecompute021Downstream(t *testing.T) {
	env := checkEnv(t, checkInstall, checkController)
	reg := extension.New(extension.WithProxyStatsSource(fakeStats{}), extension.WithProcessSource(stuckProcess{}))
	archive := recapture{reg: reg, custom: true, module: downstreamModule}.capture(t, env)

	rep := readCheck(t, archive)
	if rep.Producer == nil || rep.Producer.Registry != kgwbundle.RegistryCustom || rep.Producer.Module != downstreamModule {
		t.Fatalf("producer %+v, want registry custom and module %s", rep.Producer, downstreamModule)
	}
	f, _ := recordedOf(t, rep, code021)
	if f.CompareState != kgwbundle.ComparePresent || f.Severity != kgwbundle.SeverityWarning {
		t.Fatalf("recorded 021 %+v, want a warning with compare present", f)
	}

	code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
	if slices.Contains(recomputedCodes(a), code021) {
		t.Errorf("recomputed findings %v, want no 021", recomputedCodes(a))
	}
	oneDifference(t, a, code021, offline.UndecidedOffline, bundleview.ReasonProducerNotStock)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// TestRecompute021Controller: a rollout past its progress deadline with one
// ready replica and a current status. The recorded and recomputed 021 have
// the same key and reason, so there is no difference; exit 1. No Pod
// evidence is expected: on v0.10.0 it needs a complete cluster-wide Pod list.
func TestRecompute021Controller(t *testing.T) {
	env := checkEnv(t, checkInstall, "testdata/check/controller-stuck.yaml")
	archive := recapture{}.capture(t, env)

	f, _ := recordedOf(t, readCheck(t, archive), code021)
	if f.CompareState != kgwbundle.ComparePresent {
		t.Fatalf("recorded 021 compare %s, want present", f.CompareState)
	}
	code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
	var got []bundleview.RecomputedFinding
	for _, in := range a.Recomputed.Installs {
		for _, r := range in.Findings {
			if r.Code == code021 {
				got = append(got, r)
			}
		}
	}
	if len(got) != 1 || got[0].Compare == nil || got[0].Compare.Key != f.CompareKey || got[0].Compare.Reason != f.CompareReason {
		t.Fatalf("recomputed 021 %+v, want key %q and reason %q", got, f.CompareKey, f.CompareReason)
	}
	if ds := differencesOf(a, code021); len(ds) != 0 {
		t.Errorf("021 differences %+v, want none", ds)
	}
	if code != 1 || len(offlineGaps(a)) != 0 {
		t.Errorf("exit %d, offline gaps %v; want 1 and none", code, offlineGaps(a))
	}
}

// TestRecompute021StaleStatus: as TestRecompute021Controller, with
// observedGeneration behind generation. The live check still records 021
// (the deadline reason comes before generation lag); offline both branches
// could not check, which is the selection gap beside exit 1.
func TestRecompute021StaleStatus(t *testing.T) {
	stuck, err := os.ReadFile("testdata/check/controller-stuck.yaml")
	if err != nil {
		t.Fatal(err)
	}
	stale := strings.Replace(string(stuck), "  observedGeneration: 1\n", "", 1)
	env := checkEnv(t, checkInstall, writeFixture(t, "controller-stale.yaml", stale))
	archive := recapture{}.capture(t, env)

	recordedOf(t, readCheck(t, archive), code021)
	code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	wantBranches(t, a, controllerID, bundleview.BranchCouldNotCheck, "status not current")
	g, ok := offlineGaps(a)[bundleview.GapSubjectSelection]
	if !ok || g.Count != 1 || !strings.Contains(g.Reason, "status not current") {
		t.Errorf("offline gaps %v, want a selection gap of 1 naming the stale status", offlineGaps(a))
	}
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// projectedToken adds a projected serviceAccountToken volume to the first
// (Deployment) Pod template of a controller fixture.
func projectedToken(fixture string) string {
	return strings.Replace(fixture, "    spec:\n      containers:\n",
		"    spec:\n      volumes: [{name: token, projected: {sources: [{serviceAccountToken: {path: token, expirationSeconds: 3607}}]}}]\n      containers:\n", 1)
}

// TestRecomputeProjectedToken: the writer keeps expirationSeconds a number
// (the 4c.5 fix), so Snellius accepts the controller Deployment and both
// branches decide; before the fix both were blocked (writer/v0.2.0-projected-token).
func TestRecomputeProjectedToken(t *testing.T) {
	ctrl, err := os.ReadFile(checkController)
	if err != nil {
		t.Fatal(err)
	}
	env := checkEnv(t, checkInstall, writeFixture(t, "controller-token.yaml", projectedToken(string(ctrl))))
	archive := recapture{}.capture(t, env)

	a := bundletest.Extract(t, bytes.NewReader(archive))
	fileHas(t, a, "install/kgateway-system/kgateway.yaml", "expirationSeconds: 3607")
	_, an, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	wantBranches(t, an, controllerID, bundleview.BranchDecided, "")
	unchangedExit(t, an)
}

// secondController is a second stock install in kgateway-system, which
// --install leaves unselected.
const secondController = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: kgateway-b
  namespace: kgateway-system
  labels: {kgateway: kgateway, app.kubernetes.io/name: kgateway-b, app.kubernetes.io/component: controller}
spec:
  replicas: 1
  selector: {matchLabels: {kgateway: kgateway, app.kubernetes.io/name: kgateway-b}}
  template:
    metadata:
      labels: {kgateway: kgateway, app.kubernetes.io/name: kgateway-b, app.kubernetes.io/component: controller}
    spec: {containers: [{name: kgateway, image: cr.kgateway.dev/kgateway-dev/kgateway:v2.5.0}]}
status: {observedGeneration: 1, replicas: 1, updatedReplicas: 1, readyReplicas: 1, availableReplicas: 1}
`

// TestRecomputePinnedInstall: a capture pinned to one of two stock installs.
// The pinned controller decides both branches, the other could not check
// either, and that is no gap: the exit is the 4c.3 one (design §15.3).
func TestRecomputePinnedInstall(t *testing.T) {
	env := checkEnv(t, checkInstall, checkController, writeFixture(t, "second.yaml", secondController))
	archive := recapture{args: []string{"--install", controllerID}}.capture(t, env)

	b, err := kgwbundle.Read(bytes.NewReader(archive), kgwbundle.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if in := b.Manifest().Scope.Installs; len(in) != 1 || in[0].Deployment != "kgateway" {
		t.Fatalf("selected installs %+v, want kgateway-system/kgateway", in)
	}
	_, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
	wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
	other := ""
	for _, in := range a.Recomputed.Installs {
		if in.Install != controllerID {
			other = in.Install
		}
	}
	if other == "" {
		t.Fatalf("result installs %+v, want the unselected one too", a.Recomputed.Installs)
	}
	wantBranches(t, a, other, bundleview.BranchCouldNotCheck, "")
	unchangedExit(t, a)
}

// unchangedExit fails unless the offline run adds nothing to a's exit code:
// no offline gap and no recomputed warning or error (design §15.6).
func unchangedExit(t *testing.T, a bundleview.Analysis) {
	t.Helper()
	if len(offlineGaps(a)) != 0 || a.Recomputed.HasFinding() {
		t.Errorf("offline gaps %v, recomputed findings %v; want neither", offlineGaps(a), recomputedCodes(a))
	}
}

// TestRecomputeCheckCompare005: writer/check-compare records the 005 the
// archive also shows, so the recomputed 005 matches it: no 005 difference,
// exit 1 as in 4c.3.
func TestRecomputeCheckCompare005(t *testing.T) {
	code, a, _ := analyzeWith(t, conformance(t, "writer/check-compare"), app.Config{}, app.BundleTestHooks{}, nil)
	if ds := differencesOf(a, code005); len(ds) != 0 || !slices.Contains(recomputedCodes(a), code005) {
		t.Errorf("005 differences %+v, recomputed %v; want none and a recomputed 005", ds, recomputedCodes(a))
	}
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// recorded005 is the 005 of writer/check-compare as check.json has it; its
// key names the controller of every writer fixture.
func recorded005() map[string]any {
	return map[string]any{"id": "f1-5xwani5tunmffmqygyu7f2xulv", "code": code005, "slug": "controller-not-ready", "severity": "error",
		"resource": map[string]any{"group": "apps", "kind": "Deployment", "namespace": "kgateway-system", "name": "kgateway"},
		"message":  "Controller not ready (0 of 1 replicas)",
		"compare": map[string]any{"key": `["kgateway-system.kgateway","KGWUI-005","not-ready","apps","Deployment","kgateway-system","kgateway",""]`,
			"reason": "not-ready"}}
}

// editReport applies edit to the item of check/check.json.
func editReport(t *testing.T, edit func(item map[string]any)) manifestEdit {
	return func(_ map[string]any, members map[string][]byte) {
		var doc map[string]any
		if err := json.Unmarshal(members["check/check.json"], &doc); err != nil {
			t.Fatal(err)
		}
		edit(doc["item"].(map[string]any))
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		members["check/check.json"] = data
	}
}

// firstInstall is the first recorded install of a report item.
func firstInstall(item map[string]any) map[string]any {
	return item["installs"].([]any)[0].(map[string]any)
}

// with005 adds f to the first install of a report that has no 005, counting it.
func with005(f map[string]any) func(item map[string]any) {
	return func(item map[string]any) {
		in := firstInstall(item)
		fs, _ := in["findings"].([]any)
		in["findings"] = append(fs, f)
		counts := in["counts"].(map[string]any)
		counts["error"] = counts["error"].(float64) + 1
	}
}

// edit005 applies edit to the recorded 005 of a report.
func edit005(edit func(f map[string]any)) func(item map[string]any) {
	return func(item map[string]any) {
		for _, f := range firstInstall(item)["findings"].([]any) {
			if f := f.(map[string]any); f["code"] == code005 {
				edit(f)
			}
		}
	}
}

// TestRecomputeComparisonClasses: hand-edited copies of writer/check-compare
// for the classes the writer cannot produce on its own (design §15.10).
func TestRecomputeComparisonClasses(t *testing.T) {
	t.Run("another reason token, same severity", func(t *testing.T) {
		archive := repack(t, "writer/check-compare", editReport(t, edit005(func(f map[string]any) {
			f["compare"].(map[string]any)["reason"] = "scaled-to-zero"
		})))
		code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
		oneDifference(t, a, code005, offline.Changed, "")
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	})
	t.Run("other evidence facts", func(t *testing.T) {
		archive := repack(t, "writer/check-compare", editReport(t, edit005(func(f map[string]any) {
			f["evidence"] = map[string]any{"kind": "process", "pod": "kgateway-7d9f8b6c5-zzzzz", "waiting": "CrashLoopBackOff"}
		})))
		if f, _ := recordedOf(t, readCheck(t, archive), code005); f.CompareState != kgwbundle.ComparePresent {
			t.Fatalf("edited 005 compare %s, want present", f.CompareState)
		}
		code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
		if ds := differencesOf(a, code005); len(ds) != 0 {
			t.Errorf("005 differences %+v, want none", ds)
		}
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	})
}

// unusableCompares are compare values the adapter cannot use as a key.
var unusableCompares = []struct {
	name    string
	compare any
	state   kgwbundle.CompareState
}{
	// kgwbundle reads a rewritten key as present; Snellius cannot parse it.
	{"rewritten key", map[string]any{"key": "not-a-comparison-key", "reason": "not-ready"}, kgwbundle.ComparePresent},
	{"compare null", nil, kgwbundle.CompareUnusable},
	{"no key", map[string]any{"reason": "not-ready"}, kgwbundle.CompareUnusable},
	{"wrong-typed key", map[string]any{"key": 7, "reason": "not-ready"}, kgwbundle.CompareUnusable},
}

// TestRecomputeUnusableCompare: a recorded 005 whose compare cannot be used
// never takes a decided finding's place. On writer/clean it is
// undecided-offline with no key; on writer/check-compare the decided 005 is
// new-offline beside it (design §15.5).
func TestRecomputeUnusableCompare(t *testing.T) {
	for _, tc := range unusableCompares {
		setCompare := func(f map[string]any) { f["compare"] = tc.compare }
		for _, fx := range []struct {
			rel  string
			edit func(item map[string]any)
			new  bool
		}{
			{"writer/clean", with005(func() map[string]any { f := recorded005(); setCompare(f); return f }()), false},
			{"writer/check-compare", edit005(setCompare), true},
		} {
			t.Run(tc.name+" on "+fx.rel, func(t *testing.T) {
				archive := repack(t, fx.rel, editReport(t, fx.edit))
				if f, _ := recordedOf(t, readCheck(t, archive), code005); f.CompareState != tc.state {
					t.Fatalf("edited 005 compare %s, want %s", f.CompareState, tc.state)
				}
				code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
				var undecided, added int
				for _, d := range differencesOf(a, code005) {
					switch {
					case d.Class == string(offline.UndecidedOffline) && d.Key == "" && d.Recorded != nil:
						undecided++
					case d.Class == string(offline.NewOffline) && d.Recorded == nil:
						added++
					default:
						t.Errorf("unexpected 005 difference %+v", d)
					}
				}
				if want := map[bool]int{false: 0, true: 1}[fx.new]; undecided != 1 || added != want {
					t.Errorf("005: %d undecided-offline with no key, %d new-offline; want 1 and %d", undecided, added, want)
				}
				if code != 1 {
					t.Errorf("exit %d, want 1", code)
				}
			})
		}
	}
}

// TestRecomputeClearance: hand-edited writer/clean reports with a recorded
// 005 that the offline run assesses and does not find. Only a stock report
// on the same object keeps cleared-offline (design §15.2 step 4).
func TestRecomputeClearance(t *testing.T) {
	producer := func(edit func(p map[string]any)) func(item map[string]any) {
		return func(item map[string]any) { edit(item["producer"].(map[string]any)) }
	}
	for _, tc := range []struct {
		name   string
		edits  []func(item map[string]any)
		class  offline.DiffClass
		reason string
	}{
		{"stock report, same object", nil, offline.ClearedOffline, ""},
		{"registry custom", []func(map[string]any){producer(func(p map[string]any) { p["registry"] = kgwbundle.RegistryCustom })},
			offline.UndecidedOffline, bundleview.ReasonProducerNotStock},
		{"module missing", []func(map[string]any){producer(func(p map[string]any) { delete(p, "module") })},
			offline.UndecidedOffline, bundleview.ReasonProducerNotStock},
		{"install uid missing", []func(map[string]any){func(item map[string]any) {
			delete(firstInstall(item)["install"].(map[string]any), "uid")
		}}, offline.UndecidedOffline, bundleview.ReasonSubjectUIDNotRecorded},
		// A v0.2.x report: no compare on the finding and no module or registry.
		{"legacy 005, no producer fields", []func(map[string]any){
			edit005(func(f map[string]any) { delete(f, "compare") }),
			producer(func(p map[string]any) { delete(p, "module"); delete(p, "registry") }),
		}, offline.UndecidedOffline, bundleview.ReasonProducerNotStock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edits := append([]func(map[string]any){with005(recorded005())}, tc.edits...)
			archive := repack(t, "writer/clean", editReport(t, func(item map[string]any) {
				for _, e := range edits {
					e(item)
				}
			}))
			code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
			oneDifference(t, a, code005, tc.class, tc.reason)
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
		})
	}
}

// TestRecomputeDifferencesField: differences is [] when the comparison runs
// with none (writer/clean) and omitted when the recorded report is unusable,
// in JSON and YAML.
func TestRecomputeDifferencesField(t *testing.T) {
	unusable := repack(t, "writer/clean", editReport(t, func(item map[string]any) {
		firstInstall(item)["counts"].(map[string]any)["error"] = 9
	}))
	for _, tc := range []struct {
		name    string
		archive []byte
		json    string
		yaml    string
	}{
		{"compared", conformance(t, "writer/clean"), `"differences": []`, "\n  differences: []\n"},
		{"report unusable", unusable, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for format, want := range map[string]string{"json": tc.json, "yaml": tc.yaml} {
				r := analyze(t, tc.archive, false, "-o", format)
				has := strings.Contains(r.stdout, "differences")
				if want == "" && has || want != "" && !strings.Contains(r.stdout, want) {
					t.Errorf("%s: differences present %v, want %q (empty: omitted)", format, has, want)
				}
			}
		})
	}
}

// analyzeJSON runs bundle analyze -o json on archive with h and returns the
// exit code and the decoded item.
func analyzeJSON(t *testing.T, archive []byte, h app.BundleTestHooks) (int, map[string]any) {
	t.Helper()
	src := writeFixture(t, "bundle.tar.gz", string(archive))
	var out, errb bytes.Buffer
	code := run(app.NewRootWithBundleHooks(app.Config{Build: testBuild, Out: &out, Err: &errb, Now: testNow}, h), "bundle", "analyze", src, "-o", "json")
	var doc struct {
		Item map[string]any `json:"item"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("exit %d: not one JSON envelope: %v; stderr %q", code, err, errb.String())
	}
	return code, doc.Item
}

// sections43 are the 4c.3 sections of an item: the header, the recorded
// view, the proxies and the gaps that are not offline.
func sections43(item map[string]any) map[string]any {
	cov := maps.Clone(item["coverage"].(map[string]any))
	var gaps []any
	for _, g := range cov["gaps"].([]any) {
		if g.(map[string]any)["kind"] != string(bundleview.GapOffline) {
			gaps = append(gaps, g)
		}
	}
	cov["gaps"], cov["verdict"] = gaps, nil
	return map[string]any{"bundle": item["bundle"], "recorded": item["recorded"], "proxies": item["proxies"], "gaps": cov}
}

// TestRecomputeRunFailureCLI: through Cobra, a runner error, a runner panic
// and a manifest without a capture end each give one envelope with
// recomputed.ran false and the run gap, and leave every 4c.3 section as it
// is; exit 2, or 1 beside the recorded error of writer/check-compare.
func TestRecomputeRunFailureCLI(t *testing.T) {
	fail := func(context.Context, offline.Input, offline.Options) (*offline.Result, error) {
		return nil, errors.New("engine refused")
	}
	boom := func(context.Context, offline.Input, offline.Options) (*offline.Result, error) { panic("boom") }
	noEnd := func(m map[string]any, _ map[string][]byte) { delete(m, "end") }
	for _, fx := range []struct {
		rel  string
		exit int
	}{{"writer/clean", 2}, {"writer/check-compare", 1}} {
		for _, tc := range []struct {
			name string
			run  bundleview.Runner
			edit manifestEdit
		}{
			{"runner error", fail, nil},
			{"runner panic", boom, nil},
			{"no capture end", nil, noEnd},
		} {
			t.Run(fx.rel+" "+tc.name, func(t *testing.T) {
				archive := conformance(t, fx.rel)
				if tc.edit != nil {
					archive = repack(t, fx.rel, tc.edit)
				}
				// The baseline: the same archive with a runner that succeeds.
				_, base := analyzeJSON(t, archive, app.BundleTestHooks{OfflineRun: offline.Run})
				code, item := analyzeJSON(t, archive, app.BundleTestHooks{OfflineRun: tc.run})
				rec := item["recomputed"].(map[string]any)
				var runGaps int
				for _, g := range item["coverage"].(map[string]any)["gaps"].([]any) {
					if g := g.(map[string]any); g["kind"] == string(bundleview.GapOffline) && g["subject"] == bundleview.GapSubjectRun {
						runGaps++
					}
				}
				if code != fx.exit || rec["ran"] != false || runGaps != 1 {
					t.Errorf("exit %d, recomputed.ran %v, %d run gaps; want %d, false, 1", code, rec["ran"], runGaps, fx.exit)
				}
				if got, want := sections43(item), sections43(base); !reflect.DeepEqual(got, want) {
					t.Errorf("4c.3 sections changed:\n got %v\nwant %v", got, want)
				}
			})
		}
	}
}

// olderCapture is an archive under testdata/offline/writer, written once by
// a released kgwctl. Each was made by a throwaway test at that tag
// (v0.1.1, v0.2.0) that ran `kgwctl bundle --skip version` against envtest
// with the tag's fakes, the build version set to the tag, and the fixture
// install.yaml plus a controller: controller-down.yaml scaled to 0
// replicas, or controller.yaml with a projected serviceAccountToken volume
// in its Pod template.
func olderCapture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/offline/writer/" + name + ".tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRecomputeOlderWriters: archives from released writers (design §15.7).
func TestRecomputeOlderWriters(t *testing.T) {
	t.Run("v0.2.0 controller scaled to 0", func(t *testing.T) {
		archive := olderCapture(t, "v0.2.0-controller-down")
		rep := readCheck(t, archive)
		f, _ := recordedOf(t, rep, code005)
		if f.CompareState != kgwbundle.CompareAbsent || rep.Producer == nil || rep.Producer.Kgwctl != "v0.2.0" {
			t.Fatalf("recorded 005 compare %s, producer %+v; want absent from v0.2.0", f.CompareState, rep.Producer)
		}
		code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
		wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
		// The legacy match: same severity, a reason it cannot compare.
		oneDifference(t, a, code005, offline.UndecidedOffline, "")
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	})

	t.Run("v0.2.0 projected token", func(t *testing.T) {
		archive := olderCapture(t, "v0.2.0-projected-token")
		fileHas(t, bundletest.Extract(t, bytes.NewReader(archive)), "install/kgateway-system/kgateway.yaml", "expirationSeconds: '[redacted]'")
		code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
		// Snellius rejects both controller copies, so the result has no install.
		if len(a.Recomputed.Installs) != 0 || a.Offline().Selection.Decided != 0 {
			t.Errorf("result installs %+v, selection %+v; want none", a.Recomputed.Installs, a.Offline().Selection)
		}
		g, ok := offlineGaps(a)[bundleview.GapSubjectSelection]
		// Nothing is recorded but infos, so the gap is exit 2 (design §15.6 rule 2).
		if !ok || g.Count != 1 || code != 2 || a.Recorded.HasFinding() {
			t.Errorf("exit %d, offline gaps %v; want 2 with a selection gap of 1", code, offlineGaps(a))
		}
	})

	t.Run("v0.1.1 controller scaled to 0", func(t *testing.T) {
		archive := olderCapture(t, "v0.1.1-controller-down")
		b, err := kgwbundle.Read(bytes.NewReader(archive), kgwbundle.ReadOptions{})
		if err != nil || b.Manifest().FormatVersion != 0 {
			t.Fatalf("read: %v; want format 0", err)
		}
		f, _ := recordedOf(t, readCheck(t, archive), code005)
		if f.CompareState != kgwbundle.CompareAbsent {
			t.Fatalf("recorded 005 compare %s, want absent", f.CompareState)
		}
		code, a, _ := analyzeWith(t, archive, app.Config{}, app.BundleTestHooks{}, nil)
		if !slices.ContainsFunc(a.Coverage.Gaps, func(g bundleview.Gap) bool { return g.Kind == bundleview.GapMissingInput }) {
			t.Errorf("gaps %+v, want the missing-input gaps kept", a.Coverage.Gaps)
		}
		for _, in := range a.Recomputed.Installs {
			wantBranches(t, a, in.Install, bundleview.BranchCouldNotCheck, "")
		}
		if a.Offline().Selection.Decided != 0 {
			t.Errorf("selection %+v, want no decided install", a.Offline().Selection)
		}
		if _, ok := offlineGaps(a)[bundleview.GapSubjectSelection]; !ok {
			t.Errorf("offline gaps %v, want a selection gap", offlineGaps(a))
		}
		oneDifference(t, a, code005, offline.UndecidedOffline, "")
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
	})

	t.Run("v0.2.x clean", func(t *testing.T) {
		code, a, _ := analyzeWith(t, conformance(t, "writer/v0.2.x"), app.Config{}, app.BundleTestHooks{}, nil)
		wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
		if len(a.Differences) != 0 || len(offlineGaps(a)) != 0 {
			t.Errorf("differences %+v, offline gaps %v; want neither", a.Differences, offlineGaps(a))
		}
		if code != 0 {
			t.Errorf("exit %d, want 0", code)
		}
	})
}
