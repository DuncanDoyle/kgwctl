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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// ServedFile is cluster/served.json: the API server's served kinds and the
// group versions whose discovery failed (phase 4c design §5.1).
type ServedFile struct {
	Resources []ServedResource   `json:"resources"`
	Failures  []DiscoveryFailure `json:"failures"`
}

// ServedResource is one served resource of one group version; the core group is "".
type ServedResource struct {
	Group      string `json:"group"`
	Version    string `json:"version"`
	Resource   string `json:"resource"`
	Kind       string `json:"kind"`
	Namespaced bool   `json:"namespaced"`
}

// DiscoveryFailure is a group version whose resources could not be read.
// Version is empty when the failure names no group version.
type DiscoveryFailure struct {
	Group   string        `json:"group"`
	Version string        `json:"version"`
	Status  pb.ItemStatus `json:"status"`
	// Reason is the HTTP status and Kubernetes reason, or a fixed text.
	Reason string `json:"reason"`
}

// CRDsFile is cluster/crds.json: metadata of the Gateway API CRDs, no schemas.
type CRDsFile struct {
	CRDs []CRD `json:"crds"`
}

// CRD is one Gateway API CustomResourceDefinition.
type CRD struct {
	Name           string   `json:"name"`
	ServedVersions []string `json:"servedVersions"`
	// BundleVersion and Channel are the Gateway API bundle annotations.
	BundleVersion string `json:"bundleVersion,omitempty"`
	Channel       string `json:"channel,omitempty"`
}

// crdPageSize bounds each CRD list page, whose items carry full schemas.
const crdPageSize = 50

// maxAnnotation bounds a recorded CRD annotation value; a longer one is left out.
const maxAnnotation = 256

type apiCollector struct{}

// API returns the collector of cluster/served.json and cluster/crds.json. Both
// are cluster-scoped metadata reads; -n does not bound them.
func API() pb.Collector { return apiCollector{} }

// Name implements pb.Collector.
func (apiCollector) Name() string { return "api" }

// Collect implements pb.Collector. A failed read is an error item, never an
// empty file; with both reads failed the collector fails.
func (apiCollector) Collect(ctx context.Context, env pb.Env, s pb.Sink) error {
	servedErr, err := writeServed(ctx, env, s)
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
func writeServed(ctx context.Context, env pb.Env, s pb.Sink) (readErr, err error) {
	p := pb.Path{pb.ClusterDir, pb.ServedFile}
	src := pb.Source{Operation: pb.OpList}
	d, derr := discover(ctx, env)
	if derr != nil && len(d.lists) == 0 {
		s.Error(p, src, derr)
		return derr, nil
	}
	f := ServedFile{Resources: []ServedResource{}, Failures: discoveryFailures(derr)}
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
			f.Resources = append(f.Resources, ServedResource{Group: gv.Group, Version: gv.Version, Resource: r.Name, Kind: r.Kind, Namespaced: r.Namespaced})
		}
	}
	slices.SortFunc(f.Resources, func(a, b ServedResource) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Version, b.Version), cmp.Compare(a.Resource, b.Resource))
	})
	f.Resources = slices.Compact(f.Resources)
	return nil, writeJSON(ctx, s, ib.JSONServed, p, f, src)
}

// discoveryFailures lists the group versions err names, sorted; any other
// error is one failure without a group version.
func discoveryFailures(err error) []DiscoveryFailure {
	out := []DiscoveryFailure{}
	if err == nil {
		return out
	}
	var gf *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &gf) {
		return append(out, DiscoveryFailure{Status: ib.ItemStatus(err), Reason: redact.RemoteError(err)})
	}
	for gv, e := range gf.Groups {
		out = append(out, DiscoveryFailure{Group: gv.Group, Version: gv.Version, Status: ib.ItemStatus(e), Reason: redact.RemoteError(e)})
	}
	slices.SortFunc(out, func(a, b DiscoveryFailure) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Version, b.Version))
	})
	return out
}

// writeCRDs lists the CRDs page by page, keeps the Gateway API ones' metadata
// and writes crds.json. It returns the list error, and ErrSealed.
func writeCRDs(ctx context.Context, env pb.Env, s pb.Sink) (readErr, err error) {
	p := pb.Path{pb.ClusterDir, pb.CRDsFile}
	src := pb.Source{Operation: pb.OpList}
	ri := env.Dynamic.Resource(cache.CRDsGVR)
	f := CRDsFile{CRDs: []CRD{}}
	opts := metav1.ListOptions{Limit: crdPageSize}
	for {
		l, lerr := func() (*unstructured.UnstructuredList, error) {
			rctx, cancel := requestContext(ctx, env.RequestTimeout)
			defer cancel()
			return ri.List(rctx, opts)
		}()
		if lerr != nil {
			s.Error(p, src, lerr)
			return lerr, nil
		}
		for i := range l.Items {
			if c, ok := gatewayCRDMeta(&l.Items[i]); ok {
				f.CRDs = append(f.CRDs, c)
			}
		}
		if opts.Continue = l.GetContinue(); opts.Continue == "" {
			break
		}
	}
	slices.SortFunc(f.CRDs, func(a, b CRD) int { return cmp.Compare(a.Name, b.Name) })
	return nil, writeJSON(ctx, s, ib.JSONCRDs, p, f, src)
}

// gatewayCRDMeta returns u's name, served versions and bundle annotations
// when its group is a Gateway API group.
func gatewayCRDMeta(u *unstructured.Unstructured) (CRD, bool) {
	group, _, _ := unstructured.NestedString(u.Object, "spec", "group")
	if !gatewayAPIGroups[group] {
		return CRD{}, false
	}
	c := CRD{Name: u.GetName(), ServedVersions: []string{}}
	versions, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")
	for _, v := range versions {
		m, _ := v.(map[string]any)
		name, _ := m["name"].(string)
		if served, _ := m["served"].(bool); served && name != "" {
			c.ServedVersions = append(c.ServedVersions, name)
		}
	}
	ann := u.GetAnnotations()
	if v := ann[cache.BundleVersionAnnotation]; len(v) <= maxAnnotation {
		c.BundleVersion = v
	}
	if v := ann[cache.ChannelAnnotation]; len(v) <= maxAnnotation {
		c.Channel = v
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
