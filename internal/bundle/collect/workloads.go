package collect

import (
	"context"
	"maps"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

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

// boundFiles are the files a namespace outside the -n bound is recorded for.
var boundFiles = []string{pb.ServicesFile, pb.EndpointSlicesFile}

var namespaceGVR = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

type workloads struct{}

// Workloads returns the collector of Deployments, Pods, Services,
// EndpointSlices and Events in Scope.WorkloadNamespaces (nil means all), one
// List per namespace and kind under workloads/<namespace>/, plus each
// collected namespace's name and labels. Workloads are filtered per
// namespace, never per object; Events only by the window. Each namespace in
// Scope.OutsideBound gets skipped Service and EndpointSlice records, and no request.
func Workloads() pb.Collector { return workloads{} }

// Name implements pb.Collector.
func (workloads) Name() string { return "workloads" }

// Collect implements pb.Collector.
func (workloads) Collect(ctx context.Context, env pb.Env, s pb.Sink) error {
	for _, wk := range workloadKinds {
		byNS := map[string][]unstructured.Unstructured{}
		if nss := env.Scope.WorkloadNamespaces; nss == nil {
			items, err := list(ctx, env, wk.gvr, "")
			if err != nil {
				s.Error(pb.Path{pb.WorkloadsDir, wk.file}, pb.Source{Operation: pb.OpList}, err)
			}
			for _, u := range items {
				byNS[u.GetNamespace()] = append(byNS[u.GetNamespace()], u)
			}
		} else {
			for _, ns := range nss {
				if err := ctx.Err(); err != nil {
					return err
				}
				items, err := list(ctx, env, wk.gvr, ns)
				if err != nil {
					s.Error(pb.Path{pb.WorkloadsDir, ns, wk.file}, pb.Source{Namespace: ns, Operation: pb.OpList}, err)
					continue
				}
				byNS[ns] = items // an empty namespace still gets its file
			}
		}
		for _, ns := range slices.Sorted(maps.Keys(byNS)) {
			if err := writeList(ctx, env, s, wk, ns, byNS[ns]); err != nil {
				return err
			}
		}
	}
	if err := collectNamespaces(ctx, env, s); err != nil {
		return err
	}
	for _, ns := range env.Scope.OutsideBound {
		for _, f := range boundFiles {
			if err := sealed(s.Omit(pb.Path{pb.WorkloadsDir, ns, f}, pb.Source{Namespace: ns, Operation: pb.OpList}, pb.OmitOutsideBound)); err != nil {
				return err
			}
		}
	}
	return nil
}

// collectNamespaces records the name and labels of every namespace the run
// collects from: all of them when WorkloadNamespaces is nil, else those plus the -n bound.
func collectNamespaces(ctx context.Context, env pb.Env, s pb.Sink) error {
	if env.Scope.WorkloadNamespaces == nil {
		items, err := list(ctx, env, namespaceGVR, "")
		if err != nil {
			s.Error(pb.Path{pb.WorkloadsDir, pb.NamespaceFile}, pb.Source{Operation: pb.OpList}, err)
			return nil
		}
		for i := range items {
			if err := writeNamespace(ctx, s, &items[i]); err != nil {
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
		u, err := func() (*unstructured.Unstructured, error) {
			rctx, cancel := requestContext(ctx, env.RequestTimeout)
			defer cancel()
			return env.Dynamic.Resource(namespaceGVR).Get(rctx, ns, metav1.GetOptions{})
		}()
		if err != nil {
			// Namespaces are cluster-scoped, so the source names no namespace.
			s.Error(pb.Path{pb.WorkloadsDir, ns, pb.NamespaceFile}, pb.Source{Operation: pb.OpList}, err)
			continue
		}
		if err := writeNamespace(ctx, s, u); err != nil {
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

// writeList writes objs as one v1 List; Events outside the window are left out.
func writeList(ctx context.Context, env pb.Env, s pb.Sink, wk workloadKind, ns string, objs []unstructured.Unstructured) error {
	items := []any{}
	for i := range objs {
		u := &objs[i]
		if wk.kind.kind == "Event" && !inWindow(u, env.Window.Since) {
			continue
		}
		u.SetGroupVersionKind(wk.gvr.GroupVersion().WithKind(wk.kind.kind))
		items = append(items, u.Object)
	}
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
