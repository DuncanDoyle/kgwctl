package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"runtime/debug"
	"strings"

	"github.com/DuncanDoyle/snellius/pkg/extension"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/load"
	"github.com/DuncanDoyle/kgwctl/internal/print"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// snelliusModule is the module path of the Snellius engine.
const snelliusModule = "github.com/DuncanDoyle/snellius"

// unknownVersion is a producer version the build does not record.
const unknownVersion = "unknown"

// checkCollector runs one check and writes its report as check/check.json.
type checkCollector struct {
	f   *Flags
	rc  *rest.Config
	reg *extension.Registry
	// registry is kgwbundle.RegistryStock or RegistryCustom, as the report records reg.
	registry string
	build    BuildInfo
	hooks    checkTestHooks
}

// newCheckCollector returns the check collector (design §6): the path of
// `check -o json` with the run's flags over rc, which must be guarded.
func newCheckCollector(f *Flags, rc *rest.Config, reg *extension.Registry, registry string, build BuildInfo, hooks checkTestHooks) pb.Collector {
	return checkCollector{f: f, rc: rc, reg: reg, registry: registry, build: build, hooks: hooks}
}

// Name implements pb.Collector.
func (checkCollector) Name() string { return "check" }

// Collect implements pb.Collector. A report is written whatever its exit;
// without one the error is recorded and returned, so check is never ok.
func (c checkCollector) Collect(ctx context.Context, _ pb.Env, s pb.Sink) error {
	p := pb.Path{pb.CheckDir, pb.CheckFile}
	src := pb.Source{Operation: pb.OpCheck}
	report, err := checkOnce(ctx, c.f, c.rc, c.reg, c.build, c.hooks)
	var v *checkVerdict
	if err != nil && !errors.As(err, &v) {
		s.Error(p, src, err)
		return err
	}
	// Reasons are redacted and cut like any other error text (§7.1).
	for i, in := range report.Incomplete {
		if in.Reason != "" {
			report.Incomplete[i].Reason = redact.ErrorText(errors.New(in.Reason), c.rc.Host)
		}
		if in.State == load.StateDenied {
			recordDenied(s, in)
		}
	}
	// A root built without build info has no version; readers need a non-empty one.
	readInfo := debug.ReadBuildInfo
	if c.hooks.BuildInfo != nil {
		readInfo = c.hooks.BuildInfo
	}
	report.Producer = &kgwbundle.Producer{Kgwctl: cmp.Or(c.build.Version, unknownVersion), Snellius: snelliusVersion(readInfo),
		Module: mainModule(readInfo), Registry: c.registry}
	// The controller UID is bundle-only, like the producer; check -o json leaves it out.
	for i := range report.Installs {
		report.Installs[i].Install.UID = report.Installs[i].ControllerUID
	}
	var b bytes.Buffer
	if err := print.Envelope(&b, print.FormatJSON, "Check", report); err != nil {
		s.Error(p, src, err)
		return err
	}
	// The Sink records a failed write; returning it keeps check from finishing ok.
	return ib.WriteJSON(ctx, s, ib.JSONCheckReport, p, &b, src)
}

// snelliusVersion returns the Snellius module version in the build info, or
// "unknown" when the build carries none or replaces it with a directory.
func snelliusVersion(read func() (*debug.BuildInfo, bool)) string {
	const unknown = unknownVersion
	info, ok := read()
	if !ok || info == nil {
		return unknown
	}
	for _, d := range info.Deps {
		if d.Path != snelliusModule {
			continue
		}
		// A replace changes the code that was built; a directory has no version.
		if d.Replace != nil {
			d = d.Replace
		}
		return cmp.Or(d.Version, unknown)
	}
	return unknown
}

// recordDenied records a denied check input as a typed 403 at
// check/<group>/<resource>, so it gets a denied item and a grant line (§6).
// Check reads cluster-wide, so the grant is cluster-wide. A cache
// pseudo-resource such as pods#proxy is written pods-proxy.
func recordDenied(s pb.Sink, in load.Input) {
	group := cmp.Or(in.GVR.Group, pb.Core)
	res := strings.ReplaceAll(in.GVR.Resource, "#", "-")
	err := apierrors.NewForbidden(in.GVR.GroupResource(), "", errors.New("check input denied"))
	s.Error(pb.Path{pb.CheckDir, group, res}, pb.Source{Operation: pb.OpCheck}, err)
}

// mainModule returns the main module path in the build info: kgwctl's own,
// or a downstream main's. It is "unknown" when the build carries none.
func mainModule(read func() (*debug.BuildInfo, bool)) string {
	info, ok := read()
	if !ok || info == nil {
		return kgwbundle.Unknown
	}
	return cmp.Or(info.Main.Path, kgwbundle.Unknown)
}
