package collect

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/DuncanDoyle/kgwctl/internal/proxydump"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

var deploymentsGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

// gatewayClassesGVR returns GatewayClasses at the Gateway API group's
// preferred version, as the resources collector lists them. Discovery is
// bounded by ctx and RequestTimeout.
func gatewayClassesGVR(ctx context.Context, env pb.Env) (schema.GroupVersionResource, error) {
	rctx, cancel := requestContext(ctx, env.RequestTimeout)
	defer cancel()
	groups, err := apiGroups(rctx, env)
	if err != nil {
		return schema.GroupVersionResource{}, err
	}
	for _, g := range groups.Groups {
		if g.Name == gatewayGroup {
			return schema.GroupVersionResource{Group: gatewayGroup, Version: g.PreferredVersion.Version, Resource: "gatewayclasses"}, nil
		}
	}
	return schema.GroupVersionResource{}, fmt.Errorf("API group %s is not served", gatewayGroup)
}

// apiGroups reads /apis under ctx, so the request is cancelled, not left running.
func apiGroups(ctx context.Context, env pb.Env) (*metav1.APIGroupList, error) {
	rc := env.Discovery.RESTClient()
	if rc == nil {
		// A client without REST access (a fake) is bounded by waiting only.
		return proxydump.Await(ctx, env.Discovery.ServerGroups, nil)
	}
	b, err := rc.Get().AbsPath("/apis").Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	var gl metav1.APIGroupList
	if err := json.Unmarshal(b, &gl); err != nil {
		return nil, fmt.Errorf("decode API groups: %w", err)
	}
	return &gl, nil
}

type installCollector struct{}

// Install returns the collector of each selected install's controller
// Deployment, at install/<namespace>/<deployment>.yaml, and of the
// GatewayClasses Env.Keep accepts, at install/_cluster/<name>.yaml.
// Left-out GatewayClasses are counted by the resources collector, not here.
func Install() pb.Collector { return installCollector{} }

// Name implements pb.Collector.
func (installCollector) Name() string { return "install" }

// Collect implements pb.Collector.
func (installCollector) Collect(ctx context.Context, env pb.Env, s pb.Sink) error {
	for _, in := range env.Scope.Installs {
		if err := ctx.Err(); err != nil {
			return err
		}
		src := pb.Source{Namespace: in.Namespace, Operation: pb.OpList}
		f, err := pb.File(in.Deployment, pb.YAML)
		if err != nil {
			s.Error(pb.Path{pb.InstallDir}, src, err)
			continue
		}
		p := pb.Path{pb.InstallDir, in.Namespace, f}
		// A GET is an independent read with its own window (§14.4), on its error record too.
		rctx, cancel := requestContext(ctx, env.RequestTimeout)
		rctx, get := beginGet(rctx, s)
		u, err := env.Dynamic.Resource(deploymentsGVR).Namespace(in.Namespace).Get(rctx, in.Deployment, metav1.GetOptions{})
		cancel()
		if err != nil {
			get.errSink().Error(p, src, err)
			continue
		}
		u.SetGroupVersionKind(deploymentsGVR.GroupVersion().WithKind("Deployment"))
		if err := sealed(get.sink().Object(ctx, p, u, src)); err != nil {
			return err
		}
	}
	errPath := pb.Path{pb.InstallDir, pb.Cluster}
	gvr, err := gatewayClassesGVR(ctx, env)
	if err != nil {
		// Discovery failed, so no LIST was sent and no outcome is registered.
		s.Error(errPath, pb.Source{Operation: pb.OpList}, err)
		return nil
	}
	gc := kind{gvr: gvr, kind: gatewayClassGK.Kind}
	l := beginList(s, listSpec(gc, "", keepFilter(env)))
	gcs, last, err := list(ctx, env, l.run, gvr, "", pageSize)
	if err != nil {
		l.sink(0).Error(errPath, pb.Source{Operation: pb.OpList}, err)
		return nil
	}
	// Left-out GatewayClasses count in the outcome; the resources collector counts them in the manifest.
	ex := exclusions{}
	kept, _ := keepObjects(env, gc, gcs, ex)
	l.run.Done(last, len(kept), ex.list())
	for _, u := range kept {
		src := pb.Source{Operation: pb.OpList}
		f, err := pb.File(u.GetName(), pb.YAML)
		if err != nil {
			l.sink(1).Error(errPath, src, err)
			continue
		}
		if err := sealed(l.sink(1).Object(ctx, pb.Path{pb.InstallDir, pb.Cluster, f}, u, src)); err != nil {
			return err
		}
	}
	return nil
}
