package bundle

import (
	"bytes"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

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
	if testing.Short() {
		t.Skip("writes about 100Mi")
	}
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
