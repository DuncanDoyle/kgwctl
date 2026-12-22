package apptest

import (
	"bytes"
	"testing"
	"time"

	"github.com/DuncanDoyle/xdsview/pkg/envoy/provenance"

	"github.com/DuncanDoyle/kgwctl/internal/app"
)

// CaptureTime is the fixed clock of the live proxy routes tests.
var CaptureTime = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

// RunRoutes runs the root command with h's dialer, a fixed clock and kubeconfig.
func RunRoutes(t *testing.T, kubeconfig string, h app.ProxyTestHooks, args ...string) Result {
	t.Helper()
	return RunRoutesModules(t, kubeconfig, h, nil, args...)
}

// RunRoutesModules is RunRoutes with provenance modules; nil is the default.
func RunRoutesModules(t *testing.T, kubeconfig string, h app.ProxyTestHooks, mods []provenance.Module, args ...string) Result {
	t.Helper()
	var out, errb bytes.Buffer
	cfg := app.Config{Build: TestBuild, Out: &out, Err: &errb, Now: func() time.Time { return CaptureTime }, Modules: mods}
	root := app.NewRootWithProxyHooks(cfg, h)
	start := time.Now()
	code := Run(root, append([]string{"--kubeconfig", kubeconfig}, args...)...)
	return Result{Code: code, Stdout: out.String(), Stderr: errb.String(), Took: time.Since(start)}
}
