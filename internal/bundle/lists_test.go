package bundle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

var (
	podsGVR   = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	routesGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
	nsGVR     = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	crdGVR    = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
)

// stepClock advances one second on every reading, so each window is ordered.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *stepClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

// listHarness is a writer on a step clock, with one collector's seam.
type listHarness struct {
	*harness
	s *sink
}

func newListHarness(t *testing.T) *listHarness {
	t.Helper()
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	h.w.now = (&stepClock{t: t0}).now
	return &listHarness{harness: h, s: h.w.Sink("c").(*sink)}
}

// read finalizes the archive and reads it back through kgwbundle.
func (h *listHarness) read(t *testing.T) *kgwbundle.Bundle {
	t.Helper()
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	return readBack(t, h.harness)
}

func object(apiVersion, kind, ns, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind,
		"metadata": map[string]any{"name": name, "uid": "u-" + ns + "-" + name}}}
	if ns != "" {
		u.SetNamespace(ns)
	}
	return u
}

// page is a decoded list page; a fake client's page reaches Check like this.
func page(apiVersion, kind string, objs ...*unstructured.Unstructured) *unstructured.UnstructuredList {
	l := &unstructured.UnstructuredList{Object: map[string]any{"apiVersion": apiVersion, "kind": kind}}
	for _, u := range objs {
		l.Items = append(l.Items, *u)
	}
	return l
}

// oneShot lists one page and accounts it as the last.
func oneShot(t *testing.T, run *ListRun, l *unstructured.UnstructuredList, members int, ex []kgwbundle.ListExclusion) {
	t.Helper()
	_, p := answered(run)
	if err := run.Check(p, l, nil); err != nil {
		t.Fatalf("Check: %v", err)
	}
	run.Done(p, members, ex)
}

func mustWrite(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// listOf returns the written outcome with id, failing when the reader holds no valid one.
func listOf(t *testing.T, b *kgwbundle.Bundle, id string) kgwbundle.List {
	t.Helper()
	l, ok := b.List(id)
	if !ok {
		t.Fatalf("no valid outcome %s in %+v", id, b.Manifest().Lists)
	}
	return l
}

func status(t *testing.T, l kgwbundle.List, st kgwbundle.ListStatus, reason kgwbundle.ListReason) {
	t.Helper()
	if l.Outcome.Status != st || l.Outcome.Reason != reason {
		t.Errorf("status %s/%s, want %s/%s", l.Outcome.Status, l.Outcome.Reason, st, reason)
	}
}

func proves(t *testing.T, b *kgwbundle.Bundle, id string, want kgwbundle.Reason) {
	t.Helper()
	if _, got := b.ProveList(id); got != want {
		t.Errorf("ProveList(%s) = %q, want %q", id, got, want)
	}
}

func routePath(ns, name string) pb.Path {
	return pb.Path{pb.ResourcesDir, "gateway.networking.k8s.io", "HTTPRoute", ns, name + ".yaml"}
}

func podList(objs ...*unstructured.Unstructured) *unstructured.Unstructured {
	items := []any{}
	for _, u := range objs {
		items = append(items, u.Object)
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "List", "metadata": map[string]any{}, "items": items}}
}

// TestListOutcomes covers the writer fixtures of §14.10 for lists, each with
// the reader's expectation through kgwbundle.
func TestListOutcomes(t *testing.T) {
	keep := []kgwbundle.ListFilter{kgwbundle.FilterKeep}
	pod := func(ns, name string) *unstructured.Unstructured { return object("v1", "Pod", ns, name) }
	route := func(ns, name string) *unstructured.Unstructured {
		return object("gateway.networking.k8s.io/v1", "HTTPRoute", ns, name)
	}
	cases := []struct {
		name   string
		run    func(t *testing.T, h *listHarness)
		status kgwbundle.ListStatus
		reason kgwbundle.ListReason
		prove  kgwbundle.Reason
		check  func(t *testing.T, b *kgwbundle.Bundle, l kgwbundle.List)
	}{{
		name: "empty built-in list proves its namespace empty",
		run: func(t *testing.T, h *listHarness) {
			oneShot(t, h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw", BuiltIn: true}), page("v1", "PodList"), 0, nil)
		},
		status: kgwbundle.ListComplete,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if o := l.Outcome; *o.Listed != 0 || *o.Members != 0 || *o.Pages != 1 || !*o.BodyReceived || o.ListKind != "PodList" {
				t.Errorf("outcome %+v", o)
			}
		},
	}, {
		name: "empty Gateway API list with its conventional list kind proves nothing",
		run: func(t *testing.T, h *listHarness) {
			oneShot(t, h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw", Filters: keep}), page("gateway.networking.k8s.io/v1", "HTTPRouteList"), 0, nil)
		},
		status: kgwbundle.ListComplete, prove: kgwbundle.ReasonListEmpty,
	}, {
		name: "a built-in identity in the wrong domain proves nothing",
		run: func(t *testing.T, h *listHarness) {
			oneShot(t, h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Cluster: true, BuiltIn: true}), page("v1", "PodList"), 0, nil)
		},
		status: kgwbundle.ListComplete, prove: kgwbundle.ReasonListEmpty,
	}, {
		name: "a route list whose keep excluded nothing is complete",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Filters: keep})
			oneShot(t, run, page("gateway.networking.k8s.io/v1", "HTTPRouteList", route("a", "r"), route("b", "r")), 2, nil)
			mustWrite(t, run.Sink(1).Object(bg, routePath("a", "r"), route("a", "r"), pb.Source{}))
			mustWrite(t, run.Sink(1).Object(bg, routePath("b", "r"), route("b", "r"), pb.Source{}))
		},
		status: kgwbundle.ListComplete,
	}, {
		name: "keep exclusions in two namespaces of an all-namespaces list",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Filters: keep})
			oneShot(t, run, page("gateway.networking.k8s.io/v1", "HTTPRouteList", route("a", "r"), route("a", "x"), route("b", "y"), route("b", "z")), 1,
				[]kgwbundle.ListExclusion{{Namespace: "b", Reason: "scope", Count: 2}, {Namespace: "a", Reason: "ownership", Count: 1}})
			mustWrite(t, run.Sink(1).Object(bg, routePath("a", "r"), route("a", "r"), pb.Source{}))
		},
		status: kgwbundle.ListFiltered,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			want := []kgwbundle.ListExclusion{{Namespace: "a", Reason: "ownership", Count: 1}, {Namespace: "b", Reason: "scope", Count: 2}}
			if got := l.Outcome.Excluded; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
				t.Errorf("excluded %+v, want %+v", got, want)
			}
		},
	}, {
		name: "the same workload name in two namespaces, whole",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", BuiltIn: true})
			oneShot(t, run, page("v1", "PodList", pod("a", "p"), pod("b", "p")), 2, nil)
			mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "a", pb.PodsFile}, podList(pod("a", "p")), pb.Source{Namespace: "a"}))
			mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "b", pb.PodsFile}, podList(pod("b", "p")), pb.Source{Namespace: "b"}))
		},
		status: kgwbundle.ListComplete,
	}, {
		name: "the same workload name in two namespaces, one partition dropped at placement",
		run: func(t *testing.T, h *listHarness) {
			h.w.maxPayload = 1
			run := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", BuiltIn: true})
			oneShot(t, run, page("v1", "PodList", pod("a", "p"), pod("b", "p")), 2, nil)
			mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "a", pb.PodsFile}, podList(pod("a", "p")), pb.Source{Namespace: "a"}))
			mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "b", pb.PodsFile}, podList(pod("b", "p")), pb.Source{Namespace: "b"}))
		},
		status: kgwbundle.ListIncomplete, reason: kgwbundle.ListReasonDropped, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if o := l.Outcome; *o.Members != 2 || *o.Written != 1 || len(l.Members) != 1 {
				t.Errorf("members %d, written %d, committed %v", *o.Members, *o.Written, l.Members)
			}
		},
	}, {
		name: "a non-empty Namespace projection",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: nsGVR, Kind: "Namespace", Cluster: true, Projection: true, BuiltIn: true})
			oneShot(t, run, page("v1", "NamespaceList", object("v1", "Namespace", "", "a"), object("v1", "Namespace", "", "b")), 2, nil)
			for _, n := range []string{"a", "b"} {
				ns := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": n}}}
				mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, n, pb.NamespaceFile}, ns, pb.Source{}))
			}
		},
		status: kgwbundle.ListComplete,
	}, {
		name: "a CRD projection that keeps the Gateway API CRDs",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: crdGVR, Kind: "CustomResourceDefinition", Cluster: true, Projection: true, BuiltIn: true,
				Filters: []kgwbundle.ListFilter{kgwbundle.FilterGatewayAPICRDs}})
			crd := func(n string) *unstructured.Unstructured {
				return object("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", n)
			}
			oneShot(t, run, page("apiextensions.k8s.io/v1", "CustomResourceDefinitionList", crd("httproutes.gateway.networking.k8s.io"),
				crd("gateways.gateway.networking.k8s.io"), crd("widgets.example.com")), 1, []kgwbundle.ListExclusion{{Reason: "gateway-api-crds", Count: 1}})
			body := `{"crds":[{"name":"gateways.gateway.networking.k8s.io","servedVersions":["v1"]},{"name":"httproutes.gateway.networking.k8s.io","servedVersions":["v1"]}]}`
			mustWrite(t, WriteJSON(bg, run.Sink(2), JSONCRDs, pb.Path{pb.ClusterDir, pb.CRDsFile}, strings.NewReader(body), pb.Source{}))
		},
		status: kgwbundle.ListFiltered,
	}, {
		name: "Events are filtered by the window even with no exclusion",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: schema.GroupVersionResource{Version: "v1", Resource: "events"}, Kind: "Event", Namespace: "gw", BuiltIn: true,
				Filters: []kgwbundle.ListFilter{kgwbundle.FilterSince}})
			ev := object("v1", "Event", "gw", "e")
			oneShot(t, run, page("v1", "EventList", ev), 1, nil)
			mustWrite(t, run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "gw", pb.EventsFile}, podList(ev), pb.Source{Namespace: "gw"}))
		},
		status: kgwbundle.ListFiltered,
	}, {
		name: "a denied list allows a fallback through its error record",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
			_, p := answered(run)
			err := run.Check(p, nil, apierrors.NewForbidden(schema.GroupResource{}, "", errors.New("no")))
			run.Sink(0).Error(pb.Path{pb.ResourcesDir, "gateway.networking.k8s.io", "HTTPRoute", "gw"}, pb.Source{Operation: pb.OpList}, err)
		},
		status: kgwbundle.ListDenied, reason: kgwbundle.ListReasonNoBody, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if o := l.Outcome; !l.Fallback || *o.Pages != 0 || *o.BodyReceived || o.Observed != (kgwbundle.Observed{}) {
				t.Errorf("fallback %v, outcome %+v", l.Fallback, o)
			}
		},
	}, {
		name: "a denied list without its error record allows no fallback",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
			_, p := answered(run)
			_ = run.Check(p, nil, apierrors.NewForbidden(schema.GroupResource{}, "", errors.New("no")))
		},
		status: kgwbundle.ListDenied, reason: kgwbundle.ListReasonNoBody, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if l.Fallback {
				t.Error("fallback without an error record")
			}
		},
	}, {
		name: "a failure after one page",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw", BuiltIn: true})
			_, p := answered(run)
			mustWrite(t, run.Check(p, page("v1", "PodList", pod("gw", "a")), nil))
			run.Page(p)
			_, p = answered(run)
			err := run.Check(p, nil, apierrors.NewInternalError(errors.New("boom")))
			run.Sink(0).Error(pb.Path{pb.WorkloadsDir, "gw", pb.PodsFile}, pb.Source{Namespace: "gw", Operation: pb.OpList}, err)
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonErrorAfterPage, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if o := l.Outcome; l.Fallback || *o.Pages != 1 || *o.Listed != 1 || !*o.BodyReceived || o.Observed == (kgwbundle.Observed{}) {
				t.Errorf("fallback %v, outcome %+v", l.Fallback, o)
			}
		},
	}, {
		name: "a page naming another apiVersion is undecodable",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
			_, p := answered(run)
			err := run.Check(p, page("gateway.networking.k8s.io/v1beta1", "HTTPRouteList"), nil)
			if !errors.Is(err, errUndecodable) {
				t.Fatalf("Check = %v", err)
			}
			run.Sink(0).Error(pb.Path{pb.ResourcesDir, "gateway.networking.k8s.io", "HTTPRoute", "gw"}, pb.Source{Operation: pb.OpList}, err)
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonUndecodable, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if l.Fallback || !*l.Outcome.BodyReceived {
				t.Errorf("fallback %v, outcome %+v", l.Fallback, l.Outcome)
			}
		},
	}, {
		name: "a page whose items name another kind is refused before normalization",
		run: func(t *testing.T, h *listHarness) {
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
			_, p := answered(run)
			if err := run.Check(p, page("gateway.networking.k8s.io/v1", "HTTPRouteList", object("gateway.networking.k8s.io/v1", "GRPCRoute", "gw", "g")), nil); !errors.Is(err, errUndecodable) {
				t.Fatalf("Check = %v", err)
			}
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonUndecodable, prove: kgwbundle.ReasonListStatus,
	}, {
		name: "a member dropped at placement",
		run: func(t *testing.T, h *listHarness) {
			h.w.maxPayload = 1
			run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
			oneShot(t, run, page("gateway.networking.k8s.io/v1", "HTTPRouteList", route("gw", "a"), route("gw", "b")), 2, nil)
			mustWrite(t, run.Sink(1).Object(bg, routePath("gw", "a"), route("gw", "a"), pb.Source{}))
			mustWrite(t, run.Sink(1).Object(bg, routePath("gw", "b"), route("gw", "b"), pb.Source{}))
		},
		status: kgwbundle.ListIncomplete, reason: kgwbundle.ListReasonDropped, prove: kgwbundle.ReasonListStatus,
	}, {
		name: "registered and never sent",
		run: func(t *testing.T, h *listHarness) {
			h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw", BuiltIn: true})
		},
		status: kgwbundle.ListNotAttempted, prove: kgwbundle.ReasonListStatus,
		check: func(t *testing.T, _ *kgwbundle.Bundle, l kgwbundle.List) {
			if o := l.Outcome; o.Pages != nil || o.BodyReceived != nil || l.Fallback {
				t.Errorf("outcome %+v", o)
			}
		},
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newListHarness(t)
			tc.run(t, h)
			b := h.read(t)
			l := listOf(t, b, "l1")
			status(t, l, tc.status, tc.reason)
			proves(t, b, "l1", tc.prove)
			if tc.check != nil {
				tc.check(t, b, l)
			}
		})
	}
}

// TestEmptyListMembers: an empty resource list places no member and stays
// complete; an empty per-namespace workload file that is dropped at
// placement, or whose write lost the race with the seal, is a member loss.
func TestEmptyListMembers(t *testing.T) {
	h := newListHarness(t)
	h.w.maxPayload = 0
	routes := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
	oneShot(t, routes, page("gateway.networking.k8s.io/v1", "HTTPRouteList"), 0, nil)
	dropped := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw", BuiltIn: true})
	oneShot(t, dropped, page("v1", "PodList"), 1, nil)
	mustWrite(t, dropped.Sink(0).Object(bg, pb.Path{pb.WorkloadsDir, "gw", pb.PodsFile}, podList(), pb.Source{Namespace: "gw"}))
	late := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "ns2", BuiltIn: true})
	oneShot(t, late, page("v1", "PodList"), 1, nil)
	h.w.Seal()
	if err := late.Sink(0).Object(bg, pb.Path{pb.WorkloadsDir, "ns2", pb.PodsFile}, podList(), pb.Source{Namespace: "ns2"}); !errors.Is(err, pb.ErrSealed) {
		t.Fatalf("write after seal = %v", err)
	}
	b := h.read(t)
	status(t, listOf(t, b, "l1"), kgwbundle.ListComplete, "")
	status(t, listOf(t, b, "l2"), kgwbundle.ListIncomplete, kgwbundle.ListReasonDropped)
	status(t, listOf(t, b, "l3"), kgwbundle.ListIncomplete, kgwbundle.ListReasonLate)
	for _, id := range []string{"l2", "l3"} {
		proves(t, b, id, kgwbundle.ReasonListStatus)
	}
}

// TestListSeal: the seal freezes an outcome wherever it lands; later
// answers change nothing, and only a fallback-free status results.
func TestListSeal(t *testing.T) {
	pods := ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw", BuiltIn: true}
	one := func() *unstructured.UnstructuredList { return page("v1", "PodList", object("v1", "Pod", "gw", "a")) }
	cases := []struct {
		name   string
		run    func(t *testing.T, h *listHarness, run *ListRun)
		status kgwbundle.ListStatus
		reason kgwbundle.ListReason
		pages  int
	}{{
		name: "before the request",
		run: func(t *testing.T, h *listHarness, run *ListRun) {
			h.w.Seal()
			oneShot(t, run, one(), 1, nil)
		},
		status: kgwbundle.ListNotAttempted,
	}, {
		name: "during the first page",
		run: func(t *testing.T, h *listHarness, run *ListRun) {
			_, p := answered(run)
			h.w.Seal()
			mustWrite(t, run.Check(p, one(), nil))
			run.Done(p, 1, nil)
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonInFlight,
	}, {
		name: "after page 1 returned a continuation, before page 2 was sent",
		run: func(t *testing.T, h *listHarness, run *ListRun) {
			_, p := answered(run)
			mustWrite(t, run.Check(p, one(), nil))
			run.Page(p)
			h.w.Seal()
			_, p = answered(run)
			mustWrite(t, run.Check(p, one(), nil))
			run.Done(p, 1, nil)
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonInFlight, pages: 1,
	}, {
		name: "during a later page",
		run: func(t *testing.T, h *listHarness, run *ListRun) {
			_, p := answered(run)
			mustWrite(t, run.Check(p, one(), nil))
			run.Page(p)
			_, p = answered(run)
			h.w.Seal()
			_ = run.Check(p, nil, errors.New("late answer"))
		},
		status: kgwbundle.ListFailed, reason: kgwbundle.ListReasonInFlight, pages: 1,
	}, {
		name: "after the answer, before the sink write",
		run: func(t *testing.T, h *listHarness, run *ListRun) {
			oneShot(t, run, one(), 1, nil)
			h.w.Seal()
			if err := run.Sink(1).Object(bg, pb.Path{pb.WorkloadsDir, "gw", pb.PodsFile}, podList(object("v1", "Pod", "gw", "a")), pb.Source{}); !errors.Is(err, pb.ErrSealed) {
				t.Fatalf("write after seal = %v", err)
			}
		},
		status: kgwbundle.ListIncomplete, reason: kgwbundle.ListReasonLate, pages: 1,
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newListHarness(t)
			tc.run(t, h, h.s.List(pods))
			b := h.read(t)
			l := listOf(t, b, "l1")
			status(t, l, tc.status, tc.reason)
			proves(t, b, "l1", kgwbundle.ReasonListStatus)
			if l.Fallback {
				t.Error("fallback allowed")
			}
			if tc.status != kgwbundle.ListNotAttempted && *l.Outcome.Pages != tc.pages {
				t.Errorf("pages %d, want %d", *l.Outcome.Pages, tc.pages)
			}
		})
	}
}

// TestListCutRecord: a complete list whose member record is cut from the
// manifest reads as not proven.
func TestListCutRecord(t *testing.T) {
	write := func(t *testing.T, manifestCap int64) (*kgwbundle.Bundle, int64) {
		h := newListHarness(t)
		if manifestCap > 0 {
			h.w.lim.Manifest = manifestCap
		}
		run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
		route := object("gateway.networking.k8s.io/v1", "HTTPRoute", "gw", "r")
		oneShot(t, run, page("gateway.networking.k8s.io/v1", "HTTPRouteList", route), 1, nil)
		// Fillers sort before the member, so bounding cuts the member's record first.
		for _, n := range []string{"a", "b", "c"} {
			mustWrite(t, h.w.Sink("a").Object(bg, routePath("x", n), object("gateway.networking.k8s.io/v1", "HTTPRoute", "x", n), pb.Source{}))
		}
		mustWrite(t, run.Sink(1).Object(bg, routePath("gw", "r"), route, pb.Source{}))
		if err := h.w.Finalize([]string{"a", "c"}, Manifest{}); err != nil {
			t.Fatal(err)
		}
		var m bytes.Buffer
		mustWrite(t, WriteManifest(&m, h.w.Committed()))
		return readBack(t, h.harness), int64(m.Len())
	}
	b, full := write(t, 0)
	proves(t, b, "l1", "")
	b, _ = write(t, full-1)
	if b.Manifest().ItemsOmitted == 0 {
		t.Fatal("no item cut")
	}
	status(t, listOf(t, b, "l1"), kgwbundle.ListComplete, "")
	proves(t, b, "l1", kgwbundle.ReasonListMembers)
}

// chunks returns its parts one Read at a time.
type chunks struct{ parts []string }

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.parts[0])
	c.parts = c.parts[1:]
	return n, nil
}

// TestReadWindows: a stream's window ends at its last body byte, not at the
// request; GETs carry their own window; an item of a list uses the list's;
// two reads that ran together keep apart windows; a downstream collector's
// and a computed item carry none.
func TestReadWindows(t *testing.T) {
	h := newListHarness(t)
	metrics := pb.Path{pb.ControllerDir, "ns", "p", pb.MetricsFile}
	start := h.s.Now()
	// The body arrives in two reads with bytes, each a clock step after the last; an empty read and EOF follow.
	mustWrite(t, h.s.Window(ReadWindow{Start: start}).(*sink).Prometheus(bg, metrics,
		&chunks{parts: []string{"# TYPE up gauge\n", "up 1\n", ""}}, pb.Source{}))

	a := pb.Path{pb.InstallDir, "ns", "a.yaml"}
	b := pb.Path{pb.InstallDir, "ns", "b.yaml"}
	aStart, aEnd := h.s.Now(), h.s.Now()
	bStart, bEnd := h.s.Now(), h.s.Now()
	dep := func(n string) *unstructured.Unstructured { return object("apps/v1", "Deployment", "ns", n) }
	mustWrite(t, h.s.Window(ReadWindow{Start: aStart, End: aEnd}).Object(bg, a, dep("a"), pb.Source{}))
	mustWrite(t, h.s.Window(ReadWindow{Start: bStart, End: bEnd}).Object(bg, b, dep("b"), pb.Source{}))

	run := h.s.List(ListSpec{GVR: routesGVR, Kind: "HTTPRoute", Namespace: "gw"})
	route := object("gateway.networking.k8s.io/v1", "HTTPRoute", "gw", "r")
	oneShot(t, run, page("gateway.networking.k8s.io/v1", "HTTPRouteList", route), 1, nil)
	mustWrite(t, run.Sink(1).Object(bg, routePath("gw", "r"), route, pb.Source{}))

	downstream := pb.Path{pb.ResourcesDir, "example.com", "Widget", "gw", "w.yaml"}
	mustWrite(t, h.w.Sink("c").Object(bg, downstream, object("example.com/v1", "Widget", "gw", "w"), pb.Source{}))
	mustWrite(t, h.s.JSON(bg, JSONVersion, pb.Path{pb.ClusterDir, pb.VersionFile}, strings.NewReader(`{"v":"1"}`), pb.Source{}))
	bd := h.read(t)

	w, ok := bd.ReadWindow(metrics.String())
	if !ok || !w.Start.Equal(start) || w.End.Sub(start) != 2*time.Second {
		t.Errorf("metrics window %+v (%v), want from %v to its last byte", w, ok, start)
	}
	wa, _ := bd.ReadWindow(a.String())
	wb, _ := bd.ReadWindow(b.String())
	if !wa.Start.Equal(aStart) || !wa.End.Equal(aEnd) || !wb.Start.Equal(bStart) || !wb.End.Equal(bEnd) || !wa.End.Before(wb.Start) {
		t.Errorf("windows %+v and %+v overlap or moved", wa, wb)
	}
	wl, ok := bd.ReadWindow(routePath("gw", "r").String())
	if l := listOf(t, bd, "l1"); !ok || wl != l.Outcome.Observed || !wl.Start.Before(wl.End) {
		t.Errorf("list item window %+v (%v), outcome %+v", wl, ok, l.Outcome.Observed)
	}
	for _, p := range []string{downstream.String(), "cluster/" + pb.VersionFile} {
		if w, ok := bd.ReadWindow(p); ok {
			t.Errorf("%s has window %+v", p, w)
		}
		if rs := bd.Records(p); len(rs) != 1 || rs[0].Membership != kgwbundle.MembershipUnknown {
			t.Errorf("%s records %+v", p, rs)
		}
	}
}

// TestListsGuaranteed: the guarantee is written with no list at all, so
// "listed nothing" is told apart from an earlier writer, and survives the
// minimal and placeholder manifests; the outcomes do not.
func TestListsGuaranteed(t *testing.T) {
	h := newListHarness(t)
	b := h.read(t)
	if ls, ok := b.Lists(); !ok || len(ls) != 0 || !b.Guaranteed(kgwbundle.GuaranteeLists) {
		t.Errorf("lists %v (%v), guaranteed %v", ls, ok, b.Guaranteed(kgwbundle.GuaranteeLists))
	}
	m := populatedManifest()
	m.Guarantees = []string{kgwbundle.GuaranteeLists}
	m.Lists = []kgwbundle.ListOutcome{{ID: "l1"}, {ID: "l2"}}
	m.ListsOmitted = 1
	if mm := minimal(m); mm.Lists != nil || mm.ListsOmitted != 3 || mm.Guarantees[0] != kgwbundle.GuaranteeLists {
		t.Errorf("minimal lists %v (+%d), guarantees %v", mm.Lists, mm.ListsOmitted, mm.Guarantees)
	}
	if pm := placeholder(m); pm.Lists != nil || pm.Guarantees[0] != kgwbundle.GuaranteeLists {
		t.Errorf("placeholder lists %v, guarantees %v", pm.Lists, pm.Guarantees)
	}
}

// TestManifestWireNewFields: the manifest of the new writer equals the v0.2.0
// writer's byte for byte once the added fields are taken out (§8). The baseline
// is what v0.2.0's WriteManifest wrote for populatedManifest, unchanged since.
func TestManifestWireNewFields(t *testing.T) {
	m := populatedManifest()
	one := 1
	yes := true
	m.Guarantees = []string{kgwbundle.GuaranteeLabelsMarked, kgwbundle.GuaranteeLists, kgwbundle.GuaranteeInstallDetection}
	m.Lists = []kgwbundle.ListOutcome{{ID: "l1", Version: "v1", Resource: "pods", Kind: "Pod", Domain: kgwbundle.DomainNamespace, Namespace: "gw",
		Shape: kgwbundle.ShapeObject, Status: kgwbundle.ListComplete, Pages: &one, BodyReceived: &yes, Listed: &one, Written: &one, Members: &one,
		ListKind: "PodList", Observed: kgwbundle.Observed{Start: t0, End: t0}}}
	m.ListsOmitted = 2
	m.Items = append([]Item{}, m.Items...)
	m.Items[0].List = "l1"
	m.Items[1].Observed = kgwbundle.Observed{Start: t0, End: t0.Add(time.Second)}
	m.Detection = &kgwbundle.Detection{Status: kgwbundle.DetectionComplete, Rejected: new(0), Observed: kgwbundle.Observed{Start: t0, End: t0},
		WatchSelectors: []kgwbundle.WatchSelector{{Detector: "kgateway", Selector: "kgateway=kgateway"}}}
	m.Found = []FoundInstall{{ID: "kgateway-system.kgateway", Namespace: "kgateway-system", Deployment: "kgateway", UID: "d1", Generation: 1,
		Discovery: pb.DiscoveryScope{Mode: "all"}, ScopeSource: kgwbundle.ScopeAssumed}}
	m.FoundOmitted = 1
	want, err := os.ReadFile(filepath.Join("testdata", "manifest-v0.2.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	mustWrite(t, WriteManifest(&got, m))
	if stripped := stripKeys(t, got.Bytes()); !bytes.Equal(stripped, want) {
		t.Fatalf("manifest differs beyond the added fields:\ngot:\n%s\nwant:\n%s", stripped, want)
	}
}

// stripKeys re-renders a manifest envelope, with the writer's indent,
// without the fields this writer added: guarantees, lists, listsOmitted, each
// item's list and observed, and the scope's detection, found and foundOmitted.
func stripKeys(t *testing.T, b []byte) []byte {
	t.Helper()
	drop := func(path []string, key string) bool {
		switch strings.Join(path, "/") {
		case "item":
			return key == "guarantees" || key == "lists" || key == "listsOmitted"
		case "item/items/[]":
			return key == "list" || key == "observed"
		case "item/scope":
			return key == "detection" || key == "found" || key == "foundOmitted"
		}
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out bytes.Buffer
	mustWrite(t, copyDropping(dec, &out, nil, drop))
	var ind bytes.Buffer
	mustWrite(t, json.Indent(&ind, out.Bytes(), "", "  "))
	ind.WriteByte('\n')
	return ind.Bytes()
}

// copyDropping copies one value from dec to out, skipping each object key
// that drop names at its path; array elements add "[]" to the path.
func copyDropping(dec *json.Decoder, out *bytes.Buffer, path []string, drop func([]string, string) bool) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		if n, isNum := tok.(json.Number); isNum {
			out.WriteString(n.String())
			return nil
		}
		vb, err := json.Marshal(tok)
		out.Write(vb)
		return err
	}
	out.WriteString(d.String())
	first := true
	for dec.More() {
		sub := append(append([]string{}, path...), "[]")
		if d == '{' {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			key := k.(string)
			sub = append(append([]string{}, path...), key)
			if drop(path, key) {
				if err := copyDropping(dec, &bytes.Buffer{}, sub, drop); err != nil {
					return err
				}
				continue
			}
			if !first {
				out.WriteByte(',')
			}
			kb, _ := json.Marshal(key)
			out.Write(kb)
			out.WriteByte(':')
		} else if !first {
			out.WriteByte(',')
		}
		first = false
		if err := copyDropping(dec, out, sub, drop); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	out.WriteString(map[json.Delim]string{'{': "}", '[': "]"}[d])
	return nil
}

// stalled returns its part, then reads the clock as a stall would let time
// pass, and fails.
type stalled struct {
	part string
	s    *sink
	at   time.Time
}

func (r *stalled) Read(p []byte) (int, error) {
	if r.part != "" {
		n := copy(p, r.part)
		r.part = ""
		return n, nil
	}
	r.at = r.s.Now()
	return 0, errors.New("stream reset")
}

// TestReadWindowStalledBody: a body that stalls and then fails ends its
// window at its last byte, not at the failure (§14.4).
func TestReadWindowStalledBody(t *testing.T) {
	h := newListHarness(t)
	p := pb.Path{pb.ProxiesDir, "ns", "p", pb.LogsDir, "envoy.log"}
	r := &stalled{part: "line one\n", s: h.s}
	start := h.s.Now()
	_ = h.s.Window(ReadWindow{Start: start}).Text(bg, p, r, pb.Source{})
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	it := itemByPath(h.w.Committed().Items, p.String())
	if len(it) != 1 {
		t.Fatalf("items %+v", it)
	}
	if w := it[0].Observed; !w.Start.Equal(start) || !w.End.After(start) || !w.End.Before(r.at) {
		t.Errorf("window %+v, want it to end after %v and before the stall at %v", w, start, r.at)
	}
}

// TestReadWindowEmptyFailedBody: a body that fails before its first byte
// still records its window, ending at the failure (§14.4).
func TestReadWindowEmptyFailedBody(t *testing.T) {
	h := newListHarness(t)
	p := pb.Path{pb.ProxiesDir, "ns", "p", pb.LogsDir, "envoy.log"}
	r := &stalled{s: h.s}
	start := h.s.Now()
	_ = h.s.Window(ReadWindow{Start: start}).Text(bg, p, r, pb.Source{})
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	it := itemByPath(h.w.Committed().Items, p.String())
	if len(it) != 1 {
		t.Fatalf("items %+v", it)
	}
	if w := it[0].Observed; !w.Start.Equal(start) || !w.End.After(r.at) {
		t.Errorf("window %+v, want it from %v to after the failure at %v", w, start, r.at)
	}
}

// TestErrorKeepsWindow: an error record keeps a GET's read window; a stream
// window, which ends at a body byte, and a list's error record carry none.
func TestErrorKeepsWindow(t *testing.T) {
	h := newListHarness(t)
	get, stream := pb.Path{pb.InstallDir, "ns", "a.yaml"}, pb.Path{pb.ProxiesDir, "ns", "p", pb.StatsFile}
	start, end := h.s.Now(), h.s.Now()
	h.s.Window(ReadWindow{Start: start, End: end}).Error(get, pb.Source{}, errors.New("boom"))
	h.s.Window(ReadWindow{Start: start}).Error(stream, pb.Source{}, errors.New("boom"))
	run := h.s.List(ListSpec{GVR: podsGVR, Kind: "Pod", Namespace: "gw"})
	_, p := answered(run)
	listErr := run.Check(p, nil, errors.New("boom"))
	run.Sink(0).Error(pb.Path{pb.WorkloadsDir, "gw", pb.PodsFile}, pb.Source{}, listErr)
	if err := h.w.Finalize([]string{"c"}, Manifest{}); err != nil {
		t.Fatal(err)
	}
	items := h.w.Committed().Items
	if w := itemByPath(items, get.String())[0].Observed; w != (kgwbundle.Observed{Start: start, End: end}) {
		t.Errorf("GET error window %+v, want %v to %v", w, start, end)
	}
	for _, path := range []string{stream.String(), "workloads/gw/" + pb.PodsFile} {
		if w := itemByPath(items, path)[0].Observed; w != (kgwbundle.Observed{}) {
			t.Errorf("%s window %+v, want none", path, w)
		}
	}
}

// TestRequestWindow: without the Observe transport no attempt reports a
// write or a response, so a GET has no window and no answer.
func TestRequestWindow(t *testing.T) {
	h := newListHarness(t)
	_, q := NewRequest(bg, h.s)
	if w := q.Window(); w != (ReadWindow{}) || q.Answered() || !q.Start().IsZero() {
		t.Errorf("window %+v, answered %v, start %v; want none", w, q.Answered(), q.Start())
	}
	if _, q := NewRequest(bg, nil); q.Window() != (ReadWindow{}) || q.Answered() {
		t.Errorf("a Request without the seam has a window")
	}
}

// clockReads is a Reads seam with only a clock the test sets.
type clockReads struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockReads) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clockReads) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}
func (*clockReads) List(ListSpec) *ListRun    { return nil }
func (*clockReads) Window(ReadWindow) pb.Sink { return nil }

// traceEvent is one trace callback a tracedTransport makes, after it moves
// the clock to at: "conn" (GotConn), "write" (WroteRequest) or "resp"
// (GotFirstResponseByte).
type traceEvent struct {
	kind string
	at   time.Time
}

// tracedTransport calls the request's trace hooks in the order events lists
// them, as net/http's transports do, then answers 200, or fails when fail is set.
type tracedTransport struct {
	c      *clockReads
	events []traceEvent
	fail   bool
}

func (tt *tracedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	trace := httptrace.ContextClientTrace(req.Context())
	for _, e := range tt.events {
		tt.c.set(e.at)
		switch {
		case e.kind == "conn" && trace.GotConn != nil:
			trace.GotConn(httptrace.GotConnInfo{})
		case e.kind == "write" && trace.WroteRequest != nil:
			trace.WroteRequest(httptrace.WroteRequestInfo{})
		case e.kind == "resp" && trace.GotFirstResponseByte != nil:
			trace.GotFirstResponseByte()
		}
	}
	if tt.fail {
		return nil, errors.New("connection reset before the response")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
}

// tracedWindow sends one GET through the observer over events and returns
// its window once the body is read, at the clock's last time.
func tracedWindow(t *testing.T, events ...traceEvent) ReadWindow {
	t.Helper()
	c := &clockReads{t: t0}
	ctx, q := NewRequest(bg, c)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://api/apis/apps/v1/namespaces/a/deployments/d", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&observer{next: &tracedTransport{c: c, events: events}}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	return q.Window()
}

// at is t0 plus n seconds.
func at(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

// TestRequestCallbackOrders: a window starts at the attempt's last request
// write, never later than its response, in either callback order; a new
// connection starts the attempt over; an attempt without both a write and a
// response has no window.
func TestRequestCallbackOrders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []traceEvent
		want   ReadWindow
	}{
		{"write before response", []traceEvent{{"conn", at(1)}, {"write", at(2)}, {"resp", at(3)}}, ReadWindow{Start: at(2), End: at(3)}},
		// HTTP/2's read loop can report the headers before the writer reports its flush.
		{"response before write", []traceEvent{{"conn", at(1)}, {"resp", at(2)}, {"write", at(3)}}, ReadWindow{Start: at(2), End: at(3)}},
		{"two writes before the response", []traceEvent{{"write", at(1)}, {"write", at(2)}, {"resp", at(3)}}, ReadWindow{Start: at(2), End: at(3)}},
		// A replay on a second connection; its response beats its write report.
		{"replay on a new connection", []traceEvent{{"conn", at(1)}, {"write", at(2)}, {"conn", at(3)}, {"resp", at(4)}, {"write", at(5)}},
			ReadWindow{Start: at(4), End: at(5)}},
		// The first connection's write is reported, then the replay's response only.
		{"replay without its write", []traceEvent{{"conn", at(1)}, {"write", at(2)}, {"conn", at(3)}, {"resp", at(4)}}, ReadWindow{}},
		{"response without a write", []traceEvent{{"conn", at(1)}, {"resp", at(2)}}, ReadWindow{}},
		{"no callbacks", nil, ReadWindow{}},
	} {
		if got := tracedWindow(t, tc.events...); got != tc.want {
			t.Errorf("%s: window %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// answered sends a page of run and records what the Observe transport
// records for an answered request, so a fake page has a window.
func answered(run *ListRun) (context.Context, *Page) {
	ctx, p := run.Send(bg)
	answer(ctx)
	return ctx, p
}

// answer records one written, answered and read attempt for the recorder
// ctx carries, as the Observe transport does; nothing without one.
func answer(ctx context.Context) {
	rec, _ := ctx.Value(recorderKey{}).(*pageRecorder)
	if rec == nil {
		return
	}
	req, _ := http.NewRequest(http.MethodGet, "http://api/fake", nil)
	a := rec.begin(req)
	rec.markWrote(a)
	rec.markResp(a)
	rec.mu.Lock()
	rec.markRead(a, 1, nil)
	rec.mu.Unlock()
}
