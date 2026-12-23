package bundlecmd_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/install"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// Paths and series of the KGWUI-024 contract fixtures (design §14.10).
const (
	contractGatewayClass = "resources/gateway.networking.k8s.io/GatewayClass/_cluster/kgateway.yaml"
	contractGateway      = "resources/gateway.networking.k8s.io/Gateway/kgateway-system/http.yaml"
	contractMetrics      = "controller/kgateway-system/kgateway-7d9f8b6c5-abcde/metrics.txt"
	// withheldSeries is KGWUI-024's error signal for Gateway kgateway-system/http.
	withheldSeries = `kgateway_xds_snapshot_perclient_withheld_clients{gateway="http",namespace="kgateway-system",state="warm_withheld"} 1`
	// buildInfo makes the 2.5 checks available on both fixtures.
	buildInfo = "# TYPE kgateway_build_info gauge\nkgateway_build_info{version=\"v2.5.0\"} 1\n"
)

// contractCases are the KGWUI-024 contract fixture, its control without the
// withheld series, and the downstream-collector fixture. kgwctl asserts only
// the facts; Snellius owns the offline decision.
func contractCases() []conformanceCase {
	withheld := apptest.MetricsScraper{Body: apptest.Managed + buildInfo +
		"# TYPE kgateway_xds_snapshot_perclient_withheld_clients gauge\n" + withheldSeries + "\n"}
	control := apptest.MetricsScraper{Body: apptest.Managed + buildInfo}
	// The run's clock is real, so read windows and the Gateway's creationTimestamp share one.
	scrape := func(s apptest.MetricsScraper) func(*testing.T, *testenv.Env, *app.BundleTestHooks, *app.Config) {
		return func(_ *testing.T, _ *testenv.Env, h *app.BundleTestHooks, _ *app.Config) {
			h.Now, h.Scraper, h.Check = time.Now, s, apptest.FastHooks(s)
		}
	}
	return []conformanceCase{
		{name: "contract-024", prepare: scrape(withheld), findings: []string{"KGWUI-024"},
			check: func(t *testing.T, b *kgwbundle.Bundle) { contract024(t, b, true) }},
		{name: "contract-024-control", prepare: scrape(control),
			check: func(t *testing.T, b *kgwbundle.Bundle) { contract024(t, b, false) }},
		{name: "downstream-collector", prepare: func(_ *testing.T, _ *testenv.Env, _ *app.BundleTestHooks, cfg *app.Config) {
			cfg.Collectors = []pb.Collector{widgets{}}
		}, check: downstreamFacts},
	}
}

// contract024 asserts the evidence a KGWUI-024 promotion reads, through
// kgwbundle: the GatewayClass and Gateway in proven lists, one install that
// claims the class with a whole scope from complete detection, and a
// controller metrics sample, read after the Gateway was created, from a
// verified Pod of that install. withheld says whether the sample has the series.
func contract024(t *testing.T, b *kgwbundle.Bundle, withheld bool) {
	t.Helper()
	var gc struct {
		Spec struct {
			ControllerName string `yaml:"controllerName"`
		} `yaml:"spec"`
	}
	provenObject(t, b, contractGatewayClass, &gc)
	_, found, reason := b.InstallDetection()
	if reason != "" {
		t.Fatalf("InstallDetection: %q", reason)
	}
	claims := slices.DeleteFunc(slices.Clone(found), func(f kgwbundle.FoundInstall) bool {
		return !slices.Contains(f.ControllerNames, gc.Spec.ControllerName)
	})
	if gc.Spec.ControllerName != install.UpstreamControllerName || len(claims) != 1 || !claims[0].Selected ||
		claims[0].Namespace != "kgateway-system" || !b.SelectorsWhole(claims[0].Discovery) {
		t.Fatalf("class %q claimed by %+v, want one selected install with a whole scope", gc.Spec.ControllerName, claims)
	}

	var gw struct {
		Metadata struct {
			CreationTimestamp string `yaml:"creationTimestamp"`
		} `yaml:"metadata"`
	}
	provenObject(t, b, contractGateway, &gw)

	ev, reason := kgwbundle.ItemEvidence(b, contractMetrics)
	if reason != "" {
		t.Fatalf("%s: %q", contractMetrics, reason)
	}
	w, ok := b.ReadWindow(contractMetrics)
	if r := ev.Record; !ok || r.Membership != kgwbundle.MembershipIndependent || r.Source.Identity != "verified" {
		t.Fatalf("%s: window %+v (%v), record %+v; want its own window, identity verified", contractMetrics, w, ok, r)
	}
	// creationTimestamp has one-second precision and is rounded down, so this
	// order check is loose by up to a second.
	created, err := time.Parse(time.RFC3339, gw.Metadata.CreationTimestamp)
	if err != nil || created.IsZero() || created.After(w.Start) {
		t.Errorf("Gateway created %v, sample read %v to %v; want a creation time no later than the read", created, w.Start, w.End)
	}
	// Pod attribution: the sample's Pod is a Ready Pod of the claiming install, by name and UID.
	src := ev.Record.Source
	if !slices.ContainsFunc(claims[0].Pods, func(p kgwbundle.FoundPod) bool {
		return p.Name == src.Pod && p.UID == src.UID && p.Ready && !p.Terminating
	}) {
		t.Errorf("sample from %s/%s, install Pods %+v; want a Ready Pod of the install", src.Pod, src.UID, claims[0].Pods)
	}
	if got := bytes.Contains(ev.Data, []byte(withheldSeries)); got != withheld {
		t.Errorf("sample has the withheld series %v, want %v", got, withheld)
	}
}

// provenObject decodes the committed object at path into v and fails unless
// its list proves its population.
func provenObject(t *testing.T, b *kgwbundle.Bundle, path string, v any) {
	t.Helper()
	ev, reason := kgwbundle.DecodeEvidence(b, path, kgwbundle.ContentObject, v)
	if reason != "" {
		t.Fatalf("%s: %q", path, reason)
	}
	if r := ev.Record; r.Membership != kgwbundle.MembershipList {
		t.Fatalf("%s: membership %q, want a list", path, r.Membership)
	}
	if _, reason := b.ProveList(ev.Record.List); reason != "" {
		t.Fatalf("%s: list %s not proven: %q", path, ev.Record.List, reason)
	}
}

// widgetPath is the object the downstream collector writes.
var widgetPath = pb.Path{pb.ResourcesDir, "example.com", "Widget", "default", "w.yaml"}

// widgets is a downstream collector that writes one object through the
// public pkg/bundle API, which cannot claim a list or a read window.
type widgets struct{}

func (widgets) Name() string { return "widgets" }
func (widgets) Collect(ctx context.Context, _ pb.Env, s pb.Sink) error {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "example.com/v1", "kind": "Widget",
		"metadata": map[string]any{"name": "w", "namespace": "default", "uid": "widget-uid"}}}
	return s.Object(ctx, widgetPath, u, pb.Source{})
}

// downstreamFacts: the downstream object stays without list and window,
// although every built-in list is complete or filtered.
func downstreamFacts(t *testing.T, b *kgwbundle.Bundle) {
	t.Helper()
	p := widgetPath.String()
	if _, reason := kgwbundle.ItemEvidence(b, p); reason != "" {
		t.Fatalf("%s: %q", p, reason)
	}
	if rs := b.Records(p); len(rs) != 1 || rs[0].Membership != kgwbundle.MembershipUnknown || rs[0].List != "" {
		t.Errorf("%s records %+v, want one with unknown membership and no list", p, rs)
	}
	if w, ok := b.ReadWindow(p); ok {
		t.Errorf("%s has window %+v", p, w)
	}
	lists, ok := b.Lists()
	if !ok || len(lists) == 0 {
		t.Fatal("no list facts")
	}
	for _, l := range lists {
		if s := l.Outcome.Status; s != kgwbundle.ListComplete && s != kgwbundle.ListFiltered {
			t.Errorf("list %s %s: %s", l.Outcome.ID, l.Outcome.Resource, s)
		}
		if strings.HasPrefix(l.Outcome.Group, "example.com") {
			t.Errorf("a list outcome for the downstream kind: %+v", l.Outcome)
		}
	}
	if !slices.ContainsFunc(b.Collectors(), func(c kgwbundle.CollectorEntry) bool {
		return c.Name == "widgets" && c.Status == kgwbundle.CollectorOK
	}) {
		t.Errorf("collectors %+v, want widgets ok", b.Collectors())
	}
}

// TestContractFixtures runs the contract and downstream cases' checks, which
// TestConformanceFixtures runs only when it writes the archives.
func TestContractFixtures(t *testing.T) {
	for _, tc := range contractCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, b := conformanceBundle(t, tc)
			recordedFindings(t, b, tc.findings)
			tc.check(t, b)
		})
	}
}
