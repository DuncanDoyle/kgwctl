package collect

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DuncanDoyle/snellius/pkg/cache"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// crdPageSize bounds each CRD list page, whose items carry full schemas.
const crdPageSize = 50

// maxAnnotation bounds a recorded CRD annotation value; a longer one is left out.
const maxAnnotation = 256

// apiCollector reads discovery through a client built from cfg, or through
// Env.Discovery when cfg is nil.
type apiCollector struct{ cfg *rest.Config }

// API returns the collector of cluster/served.json and cluster/crds.json, as
// kgwbundle.Served and kgwbundle.CRDs (phase 4c design §5.1). Both are
// cluster-scoped metadata reads; -n does not bound them. Discovery goes
// through Env.Discovery.
func API() pb.Collector { return apiCollector{} }

// APIFrom is API with discovery read through a client built from cfg, which
// holds the Observe transport, so served.json's window is taken there (§14.4).
func APIFrom(cfg *rest.Config) pb.Collector { return apiCollector{cfg: cfg} }

// Name implements pb.Collector.
func (apiCollector) Name() string { return "api" }

// Collect implements pb.Collector. A failed read is an error item, never an
// empty file; with both reads failed the collector fails.
func (c apiCollector) Collect(ctx context.Context, env pb.Env, s pb.Sink) error {
	servedErr, err := c.writeServed(ctx, env, s)
	if err != nil {
		return err
	}
	crdsErr, err := writeCRDs(ctx, env, s)
	if err != nil {
		return err
	}
	if servedErr != nil && crdsErr != nil {
		return servedErr
	}
	return nil
}

// writeServed writes served.json from one discovery read. It returns the read
// error when nothing was served, and ErrSealed.
func (c apiCollector) writeServed(ctx context.Context, env pb.Env, s pb.Sink) (readErr, err error) {
	p := pb.Path{pb.ClusterDir, pb.ServedFile}
	src := pb.Source{Operation: pb.OpList}
	// Discovery takes no context, so its own client carries the window's recorder.
	_, get := beginGet(ctx, s)
	denv := env
	if c.cfg != nil {
		cfg := rest.CopyConfig(c.cfg)
		cfg.Wrap(get.q.Transport)
		dc, cerr := discovery.NewDiscoveryClientForConfig(cfg)
		if cerr != nil {
			s.Error(p, src, cerr)
			return cerr, nil
		}
		denv.Discovery = dc
	}
	d, derr := discover(ctx, denv)
	if derr != nil && len(d.lists) == 0 {
		get.errSink().Error(p, src, derr)
		return derr, nil
	}
	f := kgwbundle.Served{Resources: []kgwbundle.ServedResource{}, Failures: discoveryFailures(derr)}
	if len(f.Failures) > 0 {
		// The failures are in the file; this item marks the collector partial in the manifest.
		s.Error(pb.Path{pb.ClusterDir}, src, fmt.Errorf("discovery incomplete: %d group versions failed, see %s", len(f.Failures), pb.ServedFile))
	}
	for _, l := range d.lists {
		gv, perr := schema.ParseGroupVersion(l.GroupVersion)
		if perr != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") {
				continue // a subresource
			}
			f.Resources = append(f.Resources, kgwbundle.ServedResource{Group: gv.Group, Version: gv.Version, Resource: r.Name, Kind: r.Kind, Namespaced: r.Namespaced})
		}
	}
	slices.SortFunc(f.Resources, func(a, b kgwbundle.ServedResource) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Version, b.Version), cmp.Compare(a.Resource, b.Resource))
	})
	f.Resources = slices.Compact(f.Resources)
	// The discovery read is an independent read with its own window (§14.4).
	return nil, writeJSON(ctx, get.sink(), ib.JSONServed, p, f, src)
}

// discoveryFailures lists the group versions err names, sorted; any other
// error is one failure without a group version.
func discoveryFailures(err error) []kgwbundle.DiscoveryFailure {
	out := []kgwbundle.DiscoveryFailure{}
	if err == nil {
		return out
	}
	status := func(e error) kgwbundle.ItemStatus { return kgwbundle.ItemStatus(ib.ItemStatus(e)) }
	var gf *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &gf) {
		return append(out, kgwbundle.DiscoveryFailure{Status: status(err), Reason: redact.RemoteError(err)})
	}
	for gv, e := range gf.Groups {
		out = append(out, kgwbundle.DiscoveryFailure{Group: gv.Group, Version: gv.Version, Status: status(e), Reason: redact.RemoteError(e)})
	}
	slices.SortFunc(out, func(a, b kgwbundle.DiscoveryFailure) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Version, b.Version))
	})
	return out
}

// writeCRDs lists the CRDs page by page, keeps the Gateway API ones' metadata
// and writes crds.json, the projection of the CRD list's outcome. It returns
// the list error, and ErrSealed.
func writeCRDs(ctx context.Context, env pb.Env, s pb.Sink) (readErr, err error) {
	p := pb.Path{pb.ClusterDir, pb.CRDsFile}
	src := pb.Source{Operation: pb.OpList}
	l := beginList(s, ib.ListSpec{GVR: cache.CRDsGVR, Kind: "CustomResourceDefinition", Cluster: true, Projection: true, BuiltIn: true,
		Filters: []kgwbundle.ListFilter{kgwbundle.FilterGatewayAPICRDs}})
	f := kgwbundle.CRDs{CRDs: []kgwbundle.CRD{}}
	listed := 0
	last, lerr := listPages(ctx, env, l.run, cache.CRDsGVR, "", crdPageSize, func(items []unstructured.Unstructured) {
		listed += len(items)
		for i := range items {
			if c, ok := gatewayCRDMeta(&items[i]); ok {
				f.CRDs = append(f.CRDs, c)
			}
		}
	})
	if lerr != nil {
		l.sink(0).Error(p, src, lerr)
		return lerr, nil
	}
	var ex []kgwbundle.ListExclusion
	if n := listed - len(f.CRDs); n > 0 {
		ex = []kgwbundle.ListExclusion{{Reason: string(kgwbundle.FilterGatewayAPICRDs), Count: n}}
	}
	l.run.Done(last, 1, ex)
	slices.SortFunc(f.CRDs, func(a, b kgwbundle.CRD) int { return cmp.Compare(a.Name, b.Name) })
	return nil, writeJSON(ctx, l.sink(len(f.CRDs)), ib.JSONCRDs, p, f, src)
}

// gatewayCRDMeta returns u's name, served versions and bundle annotations
// when its group is a Gateway API group.
func gatewayCRDMeta(u *unstructured.Unstructured) (kgwbundle.CRD, bool) {
	group, _, _ := unstructured.NestedString(u.Object, "spec", "group")
	if !gatewayAPIGroups[group] {
		return kgwbundle.CRD{}, false
	}
	c := kgwbundle.CRD{Name: u.GetName(), ServedVersions: []string{}}
	versions, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")
	for _, v := range versions {
		m, _ := v.(map[string]any)
		name, _ := m["name"].(string)
		if served, _ := m["served"].(bool); served && name != "" {
			c.ServedVersions = append(c.ServedVersions, name)
		}
	}
	// A value over the cap is left out and named, so readers see it as unknown, not absent.
	ann := u.GetAnnotations()
	for _, a := range []struct {
		key string
		dst *string
	}{{cache.BundleVersionAnnotation, &c.BundleVersion}, {cache.ChannelAnnotation, &c.Channel}} {
		if v := ann[a.key]; len(v) <= maxAnnotation {
			*a.dst = v
		} else {
			c.ClippedAnnotations = append(c.ClippedAnnotations, a.key)
		}
	}
	return c, true
}

// writeJSON writes v as built-in artifact a; it returns only ErrSealed.
func writeJSON(ctx context.Context, s pb.Sink, a ib.JSONArtifact, p pb.Path, v any, src pb.Source) error {
	b, err := json.Marshal(v)
	if err != nil {
		s.Error(p, src, err)
		return nil
	}
	return sealed(ib.WriteJSON(ctx, s, a, p, bytes.NewReader(b), src))
}
