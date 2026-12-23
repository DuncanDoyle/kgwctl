package bundlecmd_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/offline"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
)

// analyzeHeapBudget is the end-to-end heap budget of bundle analyze on the
// scale capture (design §15.8). Measured 2026-12-14 on darwin/arm64, go1.27.5:
// a sampled peak of 260–306 MiB over four runs.
const analyzeHeapBudget = 512 << 20

// scaleObjects is how many HTTPRoutes, Services and EndpointSlices the scale capture holds.
const scaleObjects = 5000

// heapNow reads the bytes of live and unswept heap objects.
func heapNow() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// peakHeap runs fn and returns the highest heap seen while it ran, less the
// heap before it, as bundleview's memory guard measures it.
func peakHeap(fn func()) uint64 {
	runtime.GC()
	base := heapNow()
	var stop atomic.Bool
	started := make(chan struct{})
	var sampled uint64
	var wg sync.WaitGroup
	wg.Go(func() {
		sampled = heapNow()
		close(started)
		for !stop.Load() {
			sampled = max(sampled, heapNow())
			time.Sleep(20 * time.Microsecond)
		}
	})
	<-started
	fn()
	end := heapNow()
	stop.Store(true)
	wg.Wait()
	return max(sampled, end, base) - base
}

// countWriter counts and drops what is written to it.
type countWriter struct{ n int }

func (w *countWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }

// scaleUID is a distinct UID for object i of kind k.
func scaleUID(k, i int) string { return fmt.Sprintf("00000000-0000-4000-8%03d-%012d", k, i) }

// scaleCapture is writer/clean grown to scaleObjects HTTPRoutes, Services
// and EndpointSlices in default, laid out as the writer lays them out: one
// member per route under the route list, one list member each for the
// Services and EndpointSlices, with the list records counting them.
func scaleCapture(t *testing.T) []byte {
	t.Helper()
	const routeDir = "resources/gateway.networking.k8s.io/HTTPRoute/default/"
	return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
		var routeRecord map[string]any
		for _, it := range items(m) {
			if item := it.(map[string]any); item["path"] == routeDir+"example.yaml" {
				routeRecord = item
			}
		}
		if routeRecord == nil {
			t.Fatal("writer/clean has no example route")
		}
		example := string(members[routeDir+"example.yaml"])
		var svcs, slices strings.Builder
		for i := range scaleObjects - 1 {
			name := fmt.Sprintf("app-%04d", i)
			// The example route, renamed and pointed at its own Service.
			route := strings.NewReplacer(
				"name: example\n  namespace", "name: "+name+"\n  namespace",
				"name: example\n      port", "name: "+name+"\n      port",
				"uid: 2182cab1-a942-43a0-9a4b-3f604ccf1959", "uid: "+scaleUID(1, i),
			).Replace(example)
			path := routeDir + name + ".yaml"
			members[path] = []byte(route)
			rec := maps.Clone(routeRecord)
			rec["path"] = path
			delete(rec, "redactions")
			m["items"] = append(items(m), rec)
			fmt.Fprintf(&svcs, `- apiVersion: v1
  kind: Service
  metadata:
    creationTimestamp: "2026-12-12T12:05:22Z"
    labels:
      app: %[1]s
    name: %[1]s
    namespace: default
    resourceVersion: "%[2]d"
    uid: %[3]s
  spec:
    clusterIP: 10.1.%[4]d.%[5]d
    clusterIPs:
    - 10.1.%[4]d.%[5]d
    internalTrafficPolicy: Cluster
    ipFamilies:
    - IPv4
    ipFamilyPolicy: SingleStack
    ports:
    - name: http
      port: 8080
      protocol: TCP
      targetPort: 8080
    selector:
      app: %[1]s
    sessionAffinity: None
    type: ClusterIP
  status:
    loadBalancer: {}
`, name, 1000+i, scaleUID(2, i), i/250, i%250+1)
			fmt.Fprintf(&slices, `- addressType: IPv4
  apiVersion: discovery.k8s.io/v1
  endpoints:
  - addresses:
    - 10.2.%[4]d.%[5]d
    conditions:
      ready: true
    targetRef:
      kind: Pod
      name: %[1]s-0
      namespace: default
  kind: EndpointSlice
  metadata:
    creationTimestamp: "2026-12-12T12:05:22Z"
    generation: 1
    labels:
      kubernetes.io/service-name: %[1]s
    name: %[1]s-abcde
    namespace: default
    resourceVersion: "%[2]d"
    uid: %[3]s
  ports:
  - name: http
    port: 8080
    protocol: TCP
`, name, 20000+i, scaleUID(3, i), i/250, i%250+1)
		}
		grow := func(path, add string) {
			body, ok := strings.CutSuffix(string(members[path]), "kind: List\nmetadata: {}\n")
			if !ok {
				t.Fatalf("%s is not a List member", path)
			}
			members[path] = []byte(body + add + "kind: List\nmetadata: {}\n")
		}
		grow("workloads/default/services.yaml", svcs.String())
		grow("workloads/default/endpointslices.yaml", slices.String())
		// The list records count what the members now hold.
		counts := map[string]int{"httproutes": scaleObjects, "services": scaleObjects, "endpointslices": scaleObjects}
		lists, _ := m["lists"].([]any)
		for _, l := range lists {
			rec := l.(map[string]any)
			n, ok := counts[rec["resource"].(string)]
			if !ok || (rec["domain"] == "namespace" && rec["namespace"] != "default") {
				continue
			}
			rec["listed"], rec["written"] = n, n
			if rec["resource"] == "httproutes" {
				rec["members"] = n
			}
		}
	})
}

// TestBundleAnalyzeMemory runs bundle analyze -o json on the scale capture
// from file read through output, and checks the sampled peak heap above the
// baseline against analyzeHeapBudget (design §15.8). A measurement of this
// shape, not a proof for every input: a capture spread over many namespaces
// (more, smaller members and a larger manifest) is not measured.
func TestBundleAnalyzeMemory(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("measures heap on a 15 000-object capture; the race detector inflates it")
	}
	archive := scaleCapture(t)
	src := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(src, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	size := len(archive)
	archive = nil // only the file is read; keep the bytes out of the baseline

	// The runner counts what reaches the engine; the count is not retained input.
	reached := map[string]int{}
	var a bundleview.Analysis
	var out, errb countWriter
	hooks := app.BundleTestHooks{
		OfflineRun: func(ctx context.Context, in offline.Input, o offline.Options) (*offline.Result, error) {
			for _, ob := range in.Observations {
				reached[ob.Object.GetKind()]++
			}
			return offline.Run(ctx, in, o)
		},
		Analyzed: func(got bundleview.Analysis) { a = got },
	}
	root := app.NewRootWithBundleHooks(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow}, hooks)
	var code int
	peak := peakHeap(func() { code = apptest.Run(root, "bundle", "analyze", src, "-o", "json") })
	t.Logf("%d bytes compressed, %d bytes of JSON; peak heap %d MiB, budget %d MiB",
		size, out.n, peak>>20, analyzeHeapBudget>>20)

	if code != 0 {
		t.Errorf("exit %d, want 0 (a clean capture); %d bytes on stderr", code, errb.n)
	}
	for _, kind := range []string{"HTTPRoute", "Service", "EndpointSlice"} {
		if reached[kind] < scaleObjects {
			t.Errorf("%d %s objects reached the offline run, want at least %d", reached[kind], kind, scaleObjects)
		}
	}
	// Both evaluated branches decided: the run got through snapshot assembly.
	if !a.Recomputed.Ran {
		t.Fatalf("offline run did not run: %s", a.Recomputed.Error)
	}
	wantBranches(t, a, controllerID, bundleview.BranchDecided, "")
	// Screening and assembly drop nothing generated: Snellius's notes and the
	// rejections are writer/clean's, so the measured workload did not shrink.
	_, clean, _ := analyzeWith(t, conformance(t, "writer/clean"), app.Config{}, app.BundleTestHooks{}, nil)
	if !reflect.DeepEqual(a.Recomputed.Coverage, clean.Recomputed.Coverage) {
		t.Errorf("Snellius notes = %+v, want writer/clean's %+v", a.Recomputed.Coverage, clean.Recomputed.Coverage)
	}
	if len(a.Recomputed.AdapterRejections) != 0 {
		t.Errorf("adapter rejections: %+v", a.Recomputed.AdapterRejections)
	}
	if peak > analyzeHeapBudget {
		t.Errorf("peak heap %d MiB, budget %d MiB: report to the owner, do not raise the budget",
			peak>>20, analyzeHeapBudget>>20)
	}
}
