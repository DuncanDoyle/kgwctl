package bundle

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// readBack reads the harness archive with kgwbundle.Read at the writer's size.
func readBack(t *testing.T, h *harness) *kgwbundle.Bundle {
	t.Helper()
	b, err := kgwbundle.Read(bytes.NewReader(h.buf.Bytes()), kgwbundle.ReadOptions{MaxTotal: h.w.lim.MaxSize})
	if err != nil {
		t.Fatalf("kgwbundle.Read: %v", err)
	}
	return b
}

// skipAtBudget skips a test that writes at a real size budget under -short or -race.
// `make test` and CI run this package once more without -race for them.
func skipAtBudget(t *testing.T, what string) {
	t.Helper()
	if testing.Short() || raceEnabled {
		t.Skip(what + "; runs without -race")
	}
}

// TestReadWriterArchive reads a normal writer archive: every member is
// committed, the metadata is recognized and a dropped duplicate stays a record.
func TestReadWriterArchive(t *testing.T) {
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	s := h.w.Sink("c")
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
		"metadata": map[string]any{"name": "r", "namespace": "ns"},
	}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log := pb.Path{pb.ProxiesDir, "ns", "p", pb.LogsDir, "envoy.log"}
	must(s.Object(bg, pb.Path{pb.ResourcesDir, "gateway.networking.k8s.io", "HTTPRoute", "ns", "r.yaml"}, u, pb.Source{}))
	must(s.JSON(bg, JSONVersion, pb.Path{pb.ClusterDir, pb.VersionFile}, strings.NewReader(`{"v":"1"}`), pb.Source{}))
	must(s.Prometheus(bg, pb.Path{pb.ControllerDir, "ns", "p", pb.MetricsFile}, strings.NewReader("# TYPE up gauge\nup 1\n"), pb.Source{}))
	must(s.JSON(bg, JSONConfigDump, pb.Path{pb.ProxiesDir, "ns", "p", pb.ConfigDumpFile}, strings.NewReader(`{"configs":[]}`), pb.Source{}))
	must(s.Text(bg, log, strings.NewReader("token=abc\n"), pb.Source{Namespace: "ns", Pod: "p", UID: "u-1", Container: "envoy", Operation: pb.OpLog}))
	if err := s.Text(bg, log, strings.NewReader("again\n"), pb.Source{}); err == nil {
		t.Fatal("duplicate accepted")
	}
	must(s.Omit(pb.Path{pb.ProxiesDir, "ns", "p", pb.StatsFile}, pb.Source{}, pb.OmitNoMetricsPort))
	h.w.Log("run started")
	h.w.Seal()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)

	if got := b.Unlisted(); len(got) != 0 {
		t.Errorf("unlisted members: %v", got)
	}
	for _, name := range kgwbundle.MetadataFiles {
		if st := b.Metadata(name); !st.Present || !st.Valid || st.Clipped {
			t.Errorf("%s: %+v", name, st)
		}
	}
	committed := 0
	for _, it := range h.w.Items() {
		if it.Status != pb.ItemOK {
			continue
		}
		r, data, ok := b.Committed(it.Path)
		if !ok || !r.Consistent || r.Truncated || int64(len(data)) != it.Size {
			t.Errorf("%s: committed %v, record %+v", it.Path, ok, r)
		}
		committed++
	}
	if committed != 5 {
		t.Errorf("%d committed items, want 5", committed)
	}
	rs := b.Records(log.String())
	if len(rs) != 2 || !rs[0].Committed || rs[1].Status != kgwbundle.ItemDropped || rs[1].Reason != ReasonDuplicate {
		t.Errorf("log records: %+v", rs)
	}
	if rs[0].Source.Identity != string(pb.IdentityRereadFailed) || rs[0].Redactions == 0 {
		t.Errorf("log record: %+v", rs[0])
	}
	if b.Finalization() != "complete" || b.Manifest().FormatVersion != kgwbundle.FormatVersion {
		t.Errorf("finalization %q, format %d", b.Finalization(), b.Manifest().FormatVersion)
	}
}

// TestReadLargestMembers writes members at the writer's largest sizes and
// reads them back at their exact paths: a 64Mi config dump, a 16Mi
// stats.txt and a downstream text artifact at the built-in metrics.txt path,
// past the 8Mi metrics cap.
func TestReadLargestMembers(t *testing.T) {
	skipAtBudget(t, "writes about 100Mi")
	l := mustLimits(t, 256<<20)
	h := newHarness(t, l, redact.Options{}, "")
	s := h.w.Sink("c")

	// The redactor re-indents the dump: n array elements and k string bytes
	// are sized from two small runs to fill the cap exactly. Numbers redact fast.
	dump := func(n, k int) []byte {
		return []byte(`{"configs":[{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump","version_info":"` +
			strings.Repeat(".", k) + `","pad":[` + strings.TrimSuffix(strings.Repeat("1,", n), ",") + `]}]}`)
	}
	outLen := func(n int) int64 {
		out, _, err := redact.ConfigDump(dump(n, 0), redact.Options{MaxSize: l.ConfigDump})
		if err != nil {
			t.Fatal(err)
		}
		return int64(len(out))
	}
	per := outLen(11) - outLen(10)
	base := outLen(10) - 10*per
	n, k := (l.ConfigDump-base)/per, (l.ConfigDump-base)%per
	dumpPath := pb.Path{pb.ProxiesDir, "ns", "p", pb.ConfigDumpFile}
	if err := s.JSON(bg, JSONConfigDump, dumpPath, bytes.NewReader(dump(int(n), int(k))), pb.Source{}); err != nil {
		t.Fatal(err)
	}
	// Text past its cap is cut to the largest member the writer writes.
	text := strings.Repeat(strings.Repeat(".", 99)+"\n", int(l.Other)/100+1000)
	statsPath := pb.Path{pb.ProxiesDir, "ns", "p", pb.StatsFile}
	metricsPath := pb.Path{pb.ControllerDir, "ns", "p", pb.MetricsFile}
	for _, p := range []pb.Path{statsPath, metricsPath} {
		if err := s.Text(bg, p, strings.NewReader(text), pb.Source{}); err != nil {
			t.Fatal(err)
		}
	}
	h.w.Seal()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)

	if _, data, ok := b.Committed(dumpPath.String()); !ok || int64(len(data)) != l.ConfigDump || l.ConfigDump != kgwbundle.MaxPayloadSize {
		t.Errorf("config dump: committed %v, %d bytes", ok, len(data))
	}
	for _, p := range []pb.Path{statsPath, metricsPath} {
		r, data, ok := b.Committed(p.String())
		if !ok || !r.Truncated || int64(len(data)) > l.Other || int64(len(data)) < l.Other-markerReserve-64 {
			t.Errorf("%s: committed %v, truncated %v, %d bytes", p, ok, r.Truncated, len(data))
		}
	}
	if len(b.Unlisted()) != 0 || l.Other <= l.Metrics {
		t.Errorf("unlisted %v; other cap %d, metrics cap %d", b.Unlisted(), l.Other, l.Metrics)
	}
}

// TestWriterStructuralLimits writes objects at and one past the shared YAML
// limits, under the size cap: at the limit the reader decodes the object, past
// it the writer records a gap and writes no member (D-039).
func TestWriterStructuralLimits(t *testing.T) {
	skipAtBudget(t, "writes objects at the YAML node budget")
	route := func(spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
			"metadata": map[string]any{"name": "r", "namespace": "ns"}, "spec": spec,
		}}
	}
	wide := func(n int) *unstructured.Unstructured {
		m := map[string]any{}
		for i := range n {
			m[fmt.Sprintf("k%04d", i)] = "v"
		}
		return route(map[string]any{"m": m})
	}
	long := func(n int) *unstructured.Unstructured {
		items := make([]any, n)
		for i := range items {
			items[i] = "a"
		}
		return route(map[string]any{"items": items})
	}
	check := func(n int) error {
		body, _, err := encodeYAML(long(n).Object, 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		return kgwbundle.CheckYAML(body, kgwbundle.DefaultYAMLLimits)
	}
	// Each list entry is one "- a" line; find the longest list the limits admit.
	lo, hi := int(kgwbundle.DefaultYAMLLimits.MaxNodes/3)-64, int(kgwbundle.DefaultYAMLLimits.MaxNodes/3)+64
	if check(lo) != nil || check(hi) == nil {
		t.Fatalf("node budget not between %d and %d list entries", lo, hi)
	}
	for hi-lo > 1 {
		if mid := (lo + hi) / 2; check(mid) == nil {
			lo = mid
		} else {
			hi = mid
		}
	}
	w := kgwbundle.DefaultYAMLLimits.MaxMappingKeys
	cases := []struct {
		name string
		obj  *unstructured.Unstructured
		ok   bool
	}{
		{"width-at-limit", wide(w), true}, {"width-past-limit", wide(w + 1), false},
		{"nodes-at-limit", long(lo), true}, {"nodes-past-limit", long(hi), false},
	}
	h := newHarness(t, mustLimits(t, 256<<20), redact.Options{}, "")
	s := h.w.Sink("c")
	path := func(name string) pb.Path {
		return pb.Path{pb.ResourcesDir, "gateway.networking.k8s.io", "HTTPRoute", "ns", name + ".yaml"}
	}
	for _, tc := range cases {
		err := s.Object(bg, path(tc.name), tc.obj, pb.Source{})
		if (err == nil) != tc.ok {
			t.Errorf("%s: write error %v", tc.name, err)
		}
	}
	h.w.Seal()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)
	for _, tc := range cases {
		p := path(tc.name).String()
		var v any
		ev, reason := kgwbundle.DecodeEvidence(b, p, kgwbundle.ContentObject, &v)
		rs := b.Records(p)
		switch {
		case tc.ok && (!ev.Usable || v == nil):
			t.Errorf("%s: %q, %v", tc.name, reason, ev.Err)
		case !tc.ok && (len(rs) != 1 || rs[0].Status != kgwbundle.ItemDropped || rs[0].Reason != ReasonStructureLimit || reason != kgwbundle.ReasonNotCommitted):
			t.Errorf("%s: records %+v, evidence %q", tc.name, rs, reason)
		}
	}
	if len(b.Unlisted()) != 0 {
		t.Errorf("unlisted %v", b.Unlisted())
	}
}

// TestWriterJSONLimits writes a JSON artifact at the shared JSON node budget
// and one node past it: the first is usable through the reader, the second a
// "structural limit" gap with no member.
func TestWriterJSONLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("writes JSON at the node budget")
	}
	// array is a JSON array of n scalars: n+1 nodes.
	array := func(n int64) string { return "[" + strings.Repeat("1,", int(n-1)) + "1]" }
	at := pb.Path{pb.ProxiesDir, "ns", "a", pb.CertsFile}
	past := pb.Path{pb.ProxiesDir, "ns", "b", pb.CertsFile}
	h := newHarness(t, mustLimits(t, 256<<20), redact.Options{}, "")
	s := h.w.Sink("c")
	if err := s.JSON(bg, JSONCerts, at, strings.NewReader(array(kgwbundle.DefaultJSONLimits.MaxNodes-1)), pb.Source{}); err != nil {
		t.Fatalf("at the budget: %v", err)
	}
	if err := s.JSON(bg, JSONCerts, past, strings.NewReader(array(kgwbundle.DefaultJSONLimits.MaxNodes)), pb.Source{}); err == nil {
		t.Fatal("past the budget: written")
	}
	h.w.Seal()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)
	var v any
	if ev, reason := kgwbundle.DecodeEvidence(b, at.String(), kgwbundle.ContentJSON, &v); !ev.Usable {
		t.Errorf("at the budget: %q, %v", reason, ev.Err)
	}
	rs := b.Records(past.String())
	if len(rs) != 1 || rs[0].Status != kgwbundle.ItemDropped || rs[0].Reason != ReasonStructureLimit || len(b.Unlisted()) != 0 {
		t.Errorf("past the budget: records %+v, unlisted %v", rs, b.Unlisted())
	}
}

// podTemplate is one proxy Pod as the workloads collector lists it; %06d keeps
// every Pod the same size, so the YAML estimate grows by the same per Pod.
const podTemplate = `apiVersion: v1
kind: Pod
metadata:
  labels: {app.kubernetes.io/name: http, gateway.networking.k8s.io/gateway-name: http, kgateway: kube-gateway}
  name: http-7c9d8f6b5-%06d
  namespace: kgateway-system
  ownerReferences: [{apiVersion: apps/v1, controller: true, kind: ReplicaSet, name: http-7c9d8f6b5, uid: 0a1b2c3d}]
  uid: f8332bf5-053b-4990-adf4-b4b4f8e594b3
spec:
  containers:
  - args: [--disable-hot-restart, --service-node]
    image: cr.kgateway.dev/kgateway-dev/envoy-wrapper:v2.5.0
    name: kgateway-proxy
    ports: [{containerPort: 8080, name: http, protocol: TCP}, {containerPort: 9091, name: metrics, protocol: TCP}]
    readinessProbe: {httpGet: {path: /ready, port: 8082, scheme: HTTP}, periodSeconds: 10}
    resources: {limits: {cpu: "2", memory: 1Gi}, requests: {cpu: 100m, memory: 128Mi}}
  nodeName: worker-001
  tolerations: [{effect: NoExecute, key: node.kubernetes.io/not-ready, operator: Exists, tolerationSeconds: 300}]
status:
  conditions: [{status: "True", type: Ready}, {status: "True", type: PodScheduled}]
  containerStatuses: [{image: cr.kgateway.dev/kgateway-dev/envoy-wrapper:v2.5.0, name: kgateway-proxy, ready: true, restartCount: 0}]
  phase: Running
  podIP: 10.244.0.1
`

// TestWriterPodListBudget writes a workloads Pod list at the shared YAML node
// budget and one Pod past it: the first is usable through the reader, the
// second a "structural limit" gap with no member.
func TestWriterPodListBudget(t *testing.T) {
	skipAtBudget(t, "writes Pod lists at the YAML node budget")
	list := func(n int) *unstructured.Unstructured {
		items := make([]any, n)
		for i := range items {
			var pod map[string]any
			if err := yaml.Unmarshal(fmt.Appendf(nil, podTemplate, i), &pod); err != nil {
				t.Fatal(err)
			}
			items[i] = pod
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "List", "metadata": map[string]any{}, "items": items}}
	}
	encode := func(n int) []byte {
		body, _, err := encodeYAML(list(n).Object, 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	// estimate is the least node budget CheckYAML accepts body under: the reader's estimate.
	estimate := func(body []byte) int64 {
		lo, hi := int64(1), int64(1)<<20
		for lo < hi {
			l := kgwbundle.DefaultYAMLLimits
			if l.MaxNodes = (lo + hi) / 2; kgwbundle.CheckYAML(body, l) == nil {
				hi = l.MaxNodes
			} else {
				lo = l.MaxNodes + 1
			}
		}
		return lo
	}
	per := estimate(encode(2)) - estimate(encode(1))
	// The writer admitting n Pods and refusing n+1 below proves n is the most the budget admits.
	n := int((kgwbundle.DefaultYAMLLimits.MaxNodes - (estimate(encode(1)) - per)) / per)
	h := newHarness(t, mustLimits(t, 256<<20), redact.Options{}, "")
	s := h.w.Sink("c")
	at := pb.Path{pb.WorkloadsDir, "a", pb.PodsFile}
	past := pb.Path{pb.WorkloadsDir, "b", pb.PodsFile}
	if err := s.Object(bg, at, list(n), pb.Source{Namespace: "a", Operation: pb.OpList}); err != nil {
		t.Fatalf("%d Pods: %v", n, err)
	}
	if err := s.Object(bg, past, list(n+1), pb.Source{Namespace: "b", Operation: pb.OpList}); err == nil {
		t.Fatalf("%d Pods were written", n+1)
	}
	h.w.Seal()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	b := readBack(t, h)
	var v any
	if ev, reason := kgwbundle.DecodeEvidence(b, at.String(), kgwbundle.ContentObject, &v); !ev.Usable {
		t.Errorf("%d Pods: %q, %v", n, reason, ev.Err)
	}
	rs := b.Records(past.String())
	if len(rs) != 1 || rs[0].Status != kgwbundle.ItemDropped || rs[0].Reason != ReasonStructureLimit || len(b.Unlisted()) != 0 {
		t.Errorf("%d Pods: records %+v, unlisted %v", n+1, rs, b.Unlisted())
	}
	t.Logf("%d Pods at the node budget, %d nodes each", n, per)
}
