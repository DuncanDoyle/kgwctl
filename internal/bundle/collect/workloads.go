package collect

import (
	"context"
	"maps"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// workloadKind is one workload list and the file it is written to.
type workloadKind struct {
	kind
	file string
}

var workloadKinds = []workloadKind{
	{kind{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, kind: "Deployment", namespaced: true}, pb.DeploymentsFile},
	{kind{gvr: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, kind: "Pod", namespaced: true}, pb.PodsFile},
	{kind{gvr: schema.GroupVersionResource{Version: "v1", Resource: "services"}, kind: "Service", namespaced: true}, pb.ServicesFile},
	{kind{gvr: schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, kind: "EndpointSlice", namespaced: true}, pb.EndpointSlicesFile},
	{kind{gvr: schema.GroupVersionResource{Version: "v1", Resource: "events"}, kind: "Event", namespaced: true}, pb.EventsFile},
}

var namespaceGVR = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

type workloads struct{}

// Workloads returns the collector of Deployments, Pods, Services,
// EndpointSlices and Events in Scope.WorkloadNamespaces (nil means all), one
// List per namespace and kind under workloads/<namespace>/, plus each
// collected namespace's name and labels. Workloads are filtered per
// namespace, never per object; Events only by the window. Namespaces in
// Scope.OutsideBound get no request and no record; the manifest scope shows them.
func Workloads() pb.Collector { return workloads{} }

// Name implements pb.Collector.
func (workloads) Name() string { return "workloads" }

// Collect implements pb.Collector.
func (workloads) Collect(ctx context.Context, env pb.Env, s pb.Sink) error {
	for _, wk := range workloadKinds {
		nss := env.Scope.WorkloadNamespaces
		if nss == nil {
			if err := collectAll(ctx, env, s, wk); err != nil {
				return err
			}
			continue
		}
		for _, ns := range nss {
			if err := ctx.Err(); err != nil {
				return err
			}
			l := beginList(s, workloadSpec(wk, ns))
			items, last, err := list(ctx, env, l.run, wk.gvr, ns, pageSize)
			if err != nil {
				l.sink(0).Error(pb.Path{pb.WorkloadsDir, ns, wk.file}, pb.Source{Namespace: ns, Operation: pb.OpList}, err)
				continue
			}
			ex := exclusions{}
			kept := inWindowItems(env, wk, items, ex)
			// An empty namespace still gets its file, so its loss shows.
			l.run.Done(last, 1, ex.list())
			if err := writeList(ctx, l.sink(len(kept)), wk, ns, kept); err != nil {
				return err
			}
		}
	}
	return collectNamespaces(ctx, env, s)
}

// collectAll lists wk in all namespaces at once and writes one file per
// namespace that holds any.
func collectAll(ctx context.Context, env pb.Env, s pb.Sink, wk workloadKind) error {
	l := beginList(s, workloadSpec(wk, ""))
	items, last, err := list(ctx, env, l.run, wk.gvr, "", pageSize)
	if err != nil {
		l.sink(0).Error(pb.Path{pb.WorkloadsDir, wk.file}, pb.Source{Operation: pb.OpList}, err)
		return nil
	}
	byNS := map[string][]unstructured.Unstructured{}
	for _, u := range items {
		byNS[u.GetNamespace()] = append(byNS[u.GetNamespace()], u)
	}
	ex := exclusions{}
	kept := map[string][]any{}
	for ns, objs := range byNS {
		kept[ns] = inWindowItems(env, wk, objs, ex)
	}
	l.run.Done(last, len(byNS), ex.list())
	for _, ns := range slices.Sorted(maps.Keys(byNS)) {
		if err := writeList(ctx, l.sink(len(kept[ns])), wk, ns, kept[ns]); err != nil {
			return err
		}
	}
	return nil
}

// workloadSpec is the list of wk in ns, "" for all namespaces. Events are
// always filtered by the window (§14.3).
func workloadSpec(wk workloadKind, ns string) ib.ListSpec {
	var filters []kgwbundle.ListFilter
	if wk.kind.kind == "Event" {
		filters = []kgwbundle.ListFilter{kgwbundle.FilterSince}
	}
	return listSpec(wk.kind, ns, filters)
}

// collectNamespaces records the name and labels of every namespace the run
// collects from: all of them when WorkloadNamespaces is nil, else those plus the -n bound.
func collectNamespaces(ctx context.Context, env pb.Env, s pb.Sink) error {
	if env.Scope.WorkloadNamespaces == nil {
		l := beginList(s, ib.ListSpec{GVR: namespaceGVR, Kind: "Namespace", Cluster: true, Projection: true, BuiltIn: true})
		items, last, err := list(ctx, env, l.run, namespaceGVR, "", pageSize)
		if err != nil {
			l.sink(0).Error(pb.Path{pb.WorkloadsDir, pb.NamespaceFile}, pb.Source{Operation: pb.OpList}, err)
			return nil
		}
		l.run.Done(last, len(items), nil)
		for i := range items {
			if err := writeNamespace(ctx, l.sink(1), &items[i]); err != nil {
				return err
			}
		}
		return nil
	}
	nss := slices.Concat(env.Scope.WorkloadNamespaces, env.Scope.Namespaces())
	slices.Sort(nss)
	for _, ns := range slices.Compact(nss) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var get getRead
		u, err := func() (*unstructured.Unstructured, error) {
			rctx, cancel := requestContext(ctx, env.RequestTimeout)
			defer cancel()
			rctx, get = beginGet(rctx, s)
			return env.Dynamic.Resource(namespaceGVR).Get(rctx, ns, metav1.GetOptions{})
		}()
		if err != nil {
			// Namespaces are cluster-scoped, so the source names no namespace.
			get.errSink().Error(pb.Path{pb.WorkloadsDir, ns, pb.NamespaceFile}, pb.Source{Operation: pb.OpList}, err)
			continue
		}
		if err := writeNamespace(ctx, get.sink(), u); err != nil {
			return err
		}
	}
	return nil
}

// writeNamespace writes u's name and labels only.
func writeNamespace(ctx context.Context, s pb.Sink, u *unstructured.Unstructured) error {
	md := map[string]any{"name": u.GetName()}
	if ls := u.GetLabels(); len(ls) > 0 {
		labels := map[string]any{}
		for k, v := range ls {
			labels[k] = v
		}
		md["labels"] = labels
	}
	ns := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": md}}
	return sealed(s.Object(ctx, pb.Path{pb.WorkloadsDir, u.GetName(), pb.NamespaceFile}, ns, pb.Source{Operation: pb.OpList}))
}

// inWindowItems sets wk's group, version and kind on each object and
// returns them as list items; Events outside the window are left out and
// counted per namespace in ex.
func inWindowItems(env pb.Env, wk workloadKind, objs []unstructured.Unstructured, ex exclusions) []any {
	items := []any{}
	for i := range objs {
		u := &objs[i]
		if wk.kind.kind == "Event" && !inWindow(u, env.Window.Since) {
			ex.add(u.GetNamespace(), string(kgwbundle.FilterSince))
			continue
		}
		u.SetGroupVersionKind(wk.gvr.GroupVersion().WithKind(wk.kind.kind))
		items = append(items, u.Object)
	}
	return items
}

// writeList writes items as one v1 List.
func writeList(ctx context.Context, s pb.Sink, wk workloadKind, ns string, items []any) error {
	l := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "List", "metadata": map[string]any{}, "items": items}}
	// The Sink validates ns and records a failure itself.
	return sealed(s.Object(ctx, pb.Path{pb.WorkloadsDir, ns, wk.file}, l, pb.Source{Namespace: ns, Operation: pb.OpList}))
}

// inWindow reports whether an Event's latest of lastTimestamp, eventTime and
// series.lastObservedTime is at or after since. A zero since keeps all.
func inWindow(u *unstructured.Unstructured, since time.Time) bool {
	if since.IsZero() {
		return true
	}
	// An Event with none of the three timestamps stays zero and is left out by design.
	var latest time.Time
	for _, f := range [][]string{{"lastTimestamp"}, {"eventTime"}, {"series", "lastObservedTime"}} {
		v, _, _ := unstructured.NestedString(u.Object, f...)
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil && t.After(latest) {
			latest = t
		}
	}
	return !latest.Before(since)
}
