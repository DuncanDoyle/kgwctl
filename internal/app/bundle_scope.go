package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/snellius/pkg/cache"
	"github.com/DuncanDoyle/snellius/pkg/engine"
	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"
	"github.com/DuncanDoyle/snellius/pkg/kinds"
	"github.com/DuncanDoyle/snellius/pkg/objects"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/load"
	"github.com/DuncanDoyle/kgwctl/internal/view"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// discoverySource names the interim mirror of the controller's discovery
// scope; it switches to the kgateway#15070 endpoint when that lands.
const discoverySource = "snellius M-4 (interim): " + install.DiscoveryNamespaceSelectorsEnv

// defaultControllerMetricsPort is used when an install names no metrics port.
const defaultControllerMetricsPort = 9092

// errNoSuchInstall is an --install that names no detected install.
var errNoSuchInstall = errors.New("no such install detected")

// pinnedInstalls returns the installs of all whose ID is id.
func pinnedInstalls(id string, all []engine.InstallModel) []engine.InstallModel {
	var out []engine.InstallModel
	for _, im := range all {
		if im.Resolved.ID() == id {
			out = append(out, im)
		}
	}
	return out
}

// sharedInstallID is the usage error of an --install value that the
// installs pinned all have, when there is more than one: a downstream
// detector's custom ID can equal another Deployment's ID. It names each
// Deployment, sorted.
func sharedInstallID(flag string, pinned []engine.InstallModel) error {
	if len(pinned) < 2 {
		return nil
	}
	deps := make([]string, 0, len(pinned))
	for _, im := range pinned {
		deps = append(deps, im.Resolved.Namespace+"/"+im.Resolved.Name)
	}
	slices.Sort(deps)
	return usageErr(fmt.Errorf("--install %q matches more than one install: %s", flag, strings.Join(deps, ", ")))
}

// baseScope is the Scope the flags give before any install is known.
func baseScope(f *Flags, explicitNamespace bool) pb.Scope {
	sc := pb.Scope{AllControllers: f.AllControllers}
	if explicitNamespace && !f.AllNamespaces {
		sc.Namespace = f.Namespace
	}
	return sc
}

// resolveScope resolves the root flags once into the run's Scope, the kept
// Gateways, the keep function and stderr warnings (design §3.2). An
// --install that names no detected install is a usage error (exit 2). With
// detectionIncomplete, no warning claims that no install exists.
func resolveScope(f *Flags, explicitNamespace, detectionIncomplete bool, res *load.Result) (pb.Scope, ib.GatewaySet, func(*unstructured.Unstructured) pb.ExcludeReason, []string, error) {
	sc := baseScope(f, explicitNamespace)
	all := res.Model.Installs
	selected := all
	if f.Install != "" {
		id, err := install.ParsePinned(f.Install)
		if err != nil {
			return pb.Scope{}, nil, nil, nil, usageErr(err)
		}
		if selected = pinnedInstalls(id, all); len(selected) == 0 {
			return pb.Scope{}, nil, nil, nil, usageErr(fmt.Errorf("--install %q: %w", f.Install, errNoSuchInstall))
		}
		if err := sharedInstallID(f.Install, selected); err != nil {
			return pb.Scope{}, nil, nil, nil, err
		}
	}

	nsByName := map[string]*corev1.Namespace{}
	for _, n := range res.Model.Snapshot.Namespaces {
		nsByName[n.Name] = n
	}
	nsReadable := res.Inputs[cache.NamespacesGVR].State == load.StateOK
	for _, im := range selected {
		in := pb.Install{Namespace: im.Resolved.Namespace, Deployment: im.Resolved.Name, Chosen: "detected",
			MetricsPort: im.Resolved.MetricsPort, Discovery: discoveryScope(im.Resolved.Scope, nsReadable, res.Model.Snapshot.Namespaces)}
		if f.Install != "" {
			in.Chosen = "flag"
		}
		if in.MetricsPort == 0 {
			in.MetricsPort = defaultControllerMetricsPort
		}
		sc.Installs = append(sc.Installs, in)
	}

	filter, warns := view.NewFilter(res, view.Scope{AllNamespaces: true, Install: f.Install, AllControllers: f.AllControllers,
		DetectionIncomplete: detectionIncomplete})
	switch {
	case f.AllControllers && installsAbsent(res, detectionIncomplete):
		warns = append(warns, "no kgateway install detected; controller metrics, logs and Deployment are skipped")
	case len(selected) > 1:
		warns = append(warns, fmt.Sprintf("%d kgateway installs detected; the bundle covers all of them, --install selects one", len(selected)))
	}

	served := map[schema.GroupKind]kinds.Served{}
	for _, k := range res.Served {
		served[schema.GroupKind{Group: k.Group, Kind: k.Kind}] = k
	}
	// Scope filters only while every selected install's scope is known and Namespaces were read.
	scoped := nsReadable && len(selected) > 0
	for _, im := range selected {
		scoped = scoped && im.Resolved.Scope.Mode != install.ScopeUnknown
	}
	keep := func(u *unstructured.Unstructured) pb.ExcludeReason {
		if f.AllControllers {
			return pb.ExcludeNone
		}
		if !filter.Visible(served[u.GroupVersionKind().GroupKind()], u) {
			return pb.ExcludeOwnership
		}
		ns := u.GetNamespace()
		if !scoped || ns == "" {
			return pb.ExcludeNone
		}
		for _, im := range selected {
			if im.Resolved.Scope.Contains(ns, nsByName[ns]) {
				return pb.ExcludeNone
			}
		}
		return pb.ExcludeScope
	}

	gws := keptGateways(res, sc, keep)
	sc.WorkloadNamespaces = workloadNamespaces(res, sc, keep)
	sc.OutsideBound = outsideBound(res, sc, keep)
	return sc, gws, keep, warns, nil
}

// installsAbsent reports that res has no install and that is known: detection
// completed and read its inputs (view.InstallsUnknown).
func installsAbsent(res *load.Result, detectionIncomplete bool) bool {
	return len(res.Model.Installs) == 0 && !detectionIncomplete && view.InstallsUnknown(res) == ""
}

// scopeReason maps a Snellius scope error to a fixed reason code, since the
// error can quote cluster data such as an invalid label value (§7.1).
func scopeReason(err string) string {
	switch {
	case err == "":
		return ""
	case strings.HasPrefix(err, "invalid selector:"):
		return "invalid selector"
	case strings.HasPrefix(err, "invalid "+install.DiscoveryNamespaceSelectorsEnv+":"):
		return "invalid selector list"
	case strings.Contains(err, "envFrom"):
		return "envFrom"
	case strings.Contains(err, "valueFrom"):
		return "valueFrom"
	case strings.HasPrefix(err, "no controller pod or deployment"):
		return "no controller"
	case strings.HasPrefix(err, "container "):
		return "no controller container"
	}
	return "unresolved"
}

// discoveryScope records an install's Snellius scope for the manifest.
func discoveryScope(s install.Scope, nsReadable bool, nss []*corev1.Namespace) pb.DiscoveryScope {
	d := pb.DiscoveryScope{Mode: string(s.Mode), Reason: scopeReason(s.Err), Source: discoverySource}
	switch {
	case strings.HasPrefix(s.Source, "pod "):
		d.Source += " on pod"
	case s.Source == install.SourceDeploymentTemplate:
		d.Source += " on deployment"
	}
	if s.Mode != install.ScopeSelectors {
		return d
	}
	for i := range s.Selectors {
		d.Selectors = append(d.Selectors, pb.FormatSelector(&s.Selectors[i]))
	}
	if !nsReadable {
		d.Mode, d.Reason = "namespaces-unreadable", "Namespaces could not be read; nothing is scope-filtered"
		return d
	}
	if names, known := s.Excluded(nss); known {
		d.Unwatched = names
	}
	return d
}

// keptGateways maps each kept Gateway in the -n bound to its single owning
// install; "" when no install or several claim it.
func keptGateways(res *load.Result, sc pb.Scope, keep func(*unstructured.Unstructured) pb.ExcludeReason) ib.GatewaySet {
	owners := map[objects.Ref][]string{}
	for _, im := range res.Model.Installs {
		if im.Owned == nil {
			continue
		}
		for _, g := range im.Owned.Gateways {
			ref := objects.RefOf(g)
			owners[ref] = append(owners[ref], im.Resolved.ID())
		}
	}
	gws := ib.GatewaySet{}
	for _, k := range kinds.ByCategory(res.Served, kinds.CategoryGateway) {
		for _, u := range res.Model.Snapshot.Objects[k.GVR()] {
			if (sc.Namespace != "" && u.GetNamespace() != sc.Namespace) || keep(u) != pb.ExcludeNone {
				continue
			}
			id := ""
			if o := owners[objects.RefOf(u)]; len(o) == 1 {
				id = o[0]
			}
			gws[types.NamespacedName{Namespace: u.GetNamespace(), Name: u.GetName()}] = id
		}
	}
	return gws
}

// workloadNamespaces bounds workload collection (design §3.2): install
// namespaces, kept namespaced resources and the Services kept routes name,
// within the -n bound. nil means all; --all-controllers gives the bound itself.
func workloadNamespaces(res *load.Result, sc pb.Scope, keep func(*unstructured.Unstructured) pb.ExcludeReason) []string {
	bound := sc.Namespaces()
	if sc.AllControllers {
		if bound != nil {
			slices.Sort(bound)
		}
		return bound
	}
	set := map[string]bool{}
	for _, in := range sc.Installs {
		set[in.Namespace] = true
	}
	for _, k := range res.Served {
		if !k.Namespaced {
			continue
		}
		for _, u := range res.Model.Snapshot.Objects[k.GVR()] {
			if keep(u) != pb.ExcludeNone {
				continue
			}
			set[u.GetNamespace()] = true
			if k.Category != kinds.CategoryRoute {
				continue
			}
			for _, t := range objects.RouteBackendTargets(u) {
				if t.Ref.Group == "" && t.Ref.Kind == "Service" {
					set[t.Ref.Namespace] = true
				}
			}
		}
	}
	return boundedSorted(set, bound)
}

// outsideBound returns the namespaces of Services that kept routes inside the
// -n bound name but the bound leaves out (design §5.1); nil without -n.
func outsideBound(res *load.Result, sc pb.Scope, keep func(*unstructured.Unstructured) pb.ExcludeReason) []string {
	bound := sc.Namespaces()
	if bound == nil {
		return nil
	}
	set := map[string]bool{}
	for _, k := range res.Served {
		if !k.Namespaced || k.Category != kinds.CategoryRoute {
			continue
		}
		for _, u := range res.Model.Snapshot.Objects[k.GVR()] {
			if !slices.Contains(bound, u.GetNamespace()) || keep(u) != pb.ExcludeNone {
				continue
			}
			for _, t := range objects.RouteBackendTargets(u) {
				if t.Ref.Group == "" && t.Ref.Kind == "Service" && t.Ref.Namespace != "" && !slices.Contains(bound, t.Ref.Namespace) {
					set[t.Ref.Namespace] = true
				}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(set))
}

// withReplicaNamespaces adds the replicas' namespaces to the workload
// namespaces, within the -n bound; all namespaces stay all.
func withReplicaNamespaces(sc pb.Scope, rs []pb.Replica) pb.Scope {
	if sc.WorkloadNamespaces == nil {
		return sc
	}
	set := map[string]bool{}
	for _, n := range sc.WorkloadNamespaces {
		set[n] = true
	}
	for _, r := range rs {
		set[r.Namespace] = true
	}
	sc.WorkloadNamespaces = boundedSorted(set, sc.Namespaces())
	return sc
}

// boundedSorted returns the names in set that bound allows (nil allows all), sorted and non-nil.
func boundedSorted(set map[string]bool, bound []string) []string {
	out := []string{}
	for n := range set {
		if n != "" && (bound == nil || slices.Contains(bound, n)) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// detectorInputs are the inputs the loader configures from the detectors'
// Deployment and Pod selectors (snellius setup.Build).
var detectorInputs = []schema.GroupVersionResource{cache.DeploymentsGVR, cache.PodsGVR}

// detection records install detection's outcome (design §14.6): res is the
// load, or nil when it failed with err; late is a load cut by its deadline.
// It records facts only, no verdict on the scopes detection found.
func detection(ds []install.Detector, res *load.Result, err error, late bool, obs kgwbundle.Observed) *kgwbundle.Detection {
	d := &kgwbundle.Detection{Status: kgwbundle.DetectionComplete, Observed: obs, WatchSelectors: watchSelectors(ds)}
	if res == nil {
		d.Status, d.Reason = kgwbundle.DetectionIncomplete, kgwbundle.DetectionFailed
		switch ib.ItemStatus(err) {
		case pb.ItemTimeout:
			d.Reason = kgwbundle.DetectionLoading
		case pb.ItemDenied:
			d.Reason = kgwbundle.DetectionDenied
		}
		return d
	}
	d.Rejected = new(len(res.Model.Rejected))
	var denied, failed, loading bool
	for _, gvr := range detectorInputs {
		in, ok := res.Inputs[gvr]
		denied = denied || in.State == load.StateDenied
		failed = failed || !ok || in.State == load.StateFailed
		loading = loading || in.State == load.StateLoading
	}
	// A denial outlasts a retry, so it names the cause over a failure or a deadline.
	switch {
	case denied:
		d.Status, d.Reason = kgwbundle.DetectionIncomplete, kgwbundle.DetectionDenied
	case failed:
		d.Status, d.Reason = kgwbundle.DetectionIncomplete, kgwbundle.DetectionFailed
	case loading || late:
		d.Status, d.Reason = kgwbundle.DetectionIncomplete, kgwbundle.DetectionLoading
	}
	// Over incomplete inputs the count is partial, so it is left unknown.
	if d.Status != kgwbundle.DetectionComplete {
		d.Rejected = nil
	}
	return d
}

// watchSelectors returns each detector's controller Pod watch selector; the
// loader holds the Pods that match any of them.
func watchSelectors(ds []install.Detector) []kgwbundle.WatchSelector {
	out := make([]kgwbundle.WatchSelector, 0, len(ds))
	for _, d := range ds {
		out = append(out, kgwbundle.WatchSelector{Detector: d.Name(), Selector: renderSelector(d.ControllerPodSelector())})
	}
	return out
}

// renderSelector renders s like pb.FormatSelector: "<none>" matches everything.
func renderSelector(s labels.Selector) string {
	switch {
	case s == nil:
		return kgwbundle.SelectorError
	case s.Empty():
		return kgwbundle.SelectorMatchAll
	}
	return s.String()
}

// foundInstalls records every install detection resolved, as detection saw it
// (design §14.6); none is selected yet. Empty, not nil, when there is none.
func foundInstalls(reg *extension.Registry, res *load.Result) []ib.FoundInstall {
	nsReadable := res.Inputs[cache.NamespacesGVR].State == load.StateOK
	out := []ib.FoundInstall{}
	for _, im := range res.Model.Installs {
		r := im.Resolved
		f := ib.FoundInstall{ID: r.ID(), Namespace: r.Namespace, Deployment: r.Name, ControllerNames: slices.Clone(r.ControllerNames),
			Discovery: discoveryScope(r.Scope, nsReadable, res.Model.Snapshot.Namespaces)}
		if dep := r.Deployment; dep != nil {
			f.UID, f.Generation, f.ObservedGeneration = string(dep.UID), dep.Generation, dep.Status.ObservedGeneration
			f.PodSelector, f.Detector = deploymentSelector(dep.Spec.Selector), res.Detectors[dep.UID]
		}
		f.ScopeSource, f.ScopeProvider = scopeSource(reg.ImplFor(r.Install).Scope, r.Scope.Source)
		for _, p := range r.Pods {
			f.Pods = append(f.Pods, kgwbundle.FoundPod{Name: p.Name, UID: string(p.UID), PodTemplateHash: p.Labels[appsv1.DefaultDeploymentUniqueLabelKey],
				Ready: podReady(p), Terminating: p.DeletionTimestamp != nil})
			// The scope's Pod by name and UID, since a rollout can hold Pods with other scopes.
			if f.ScopeSource == kgwbundle.ScopeFromPod && r.Scope.Source == "pod "+p.Name {
				f.ScopePod = &kgwbundle.PodRef{Name: p.Name, UID: string(p.UID)}
			}
		}
		out = append(out, f)
	}
	return out
}

// markSelected marks the found installs that sc selected.
func markSelected(found []ib.FoundInstall, sc pb.Scope) {
	for i := range found {
		found[i].Selected = slices.ContainsFunc(sc.Installs, func(in pb.Install) bool {
			return in.Namespace == found[i].Namespace && in.Deployment == found[i].Deployment
		})
	}
}

// deploymentSelector renders a Deployment's spec.selector; a nil one selects
// nothing, so it is never rendered as match-all.
func deploymentSelector(s *metav1.LabelSelector) string {
	if s == nil {
		return kgwbundle.SelectorError
	}
	return pb.FormatSelector(s)
}

// scopeSource names where a resolved scope came from: kgateway's provider reads
// a Pod or the Deployment template, any other provider is named, none assumes.
func scopeSource(p install.ScopeProvider, source string) (string, string) {
	switch _, core := p.(install.NamespaceSelectorScope); {
	case p == nil:
		return kgwbundle.ScopeAssumed, ""
	case core && strings.HasPrefix(source, "pod "):
		return kgwbundle.ScopeFromPod, ""
	case core && source == install.SourceDeploymentTemplate:
		return kgwbundle.ScopeFromTemplate, ""
	}
	// Also kgateway's provider with neither a Pod nor a template, which a detected install never has.
	return kgwbundle.ScopeFromProvider, p.Name()
}

// podReady reports the Pod's Ready condition.
func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// controllerSelectors returns each selected install's controller Pod selector,
// the Deployment's spec.selector. An install without a usable one gets an
// error naming it, so its missing controller replicas leave a trace.
func controllerSelectors(res *load.Result, sc pb.Scope) ([]ib.ControllerSelector, []error) {
	var (
		out  []ib.ControllerSelector
		errs []error
	)
	for _, in := range sc.Installs {
		skip := func(why string) {
			errs = append(errs, &ib.ReplicaError{Path: pb.Path{pb.ControllerDir, in.Namespace}, Source: pb.Source{Namespace: in.Namespace},
				Err: fmt.Errorf("install %s/%s: %s; controller replicas not inventoried", in.Namespace, in.Deployment, why)})
		}
		i := slices.IndexFunc(res.Model.Installs, func(im engine.InstallModel) bool {
			return im.Resolved.Namespace == in.Namespace && im.Resolved.Name == in.Deployment
		})
		if i < 0 || res.Model.Installs[i].Resolved.Deployment == nil {
			skip("no Deployment")
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(res.Model.Installs[i].Resolved.Deployment.Spec.Selector)
		if err != nil || sel.Empty() {
			skip("no valid Deployment selector")
			continue
		}
		out = append(out, ib.ControllerSelector{Install: in, Selector: sel})
	}
	return out, errs
}
