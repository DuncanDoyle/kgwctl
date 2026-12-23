package app_test

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/DuncanDoyle/snellius/pkg/install"

	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

// waitNoWatches fails unless p saw at least one watch and has none open within 2s.
func waitNoWatches(t *testing.T, p *testenv.Proxy) {
	t.Helper()
	if p.WatchesSeen() == 0 {
		t.Fatal("no watch was ever opened, so the cleanup check proves nothing")
	}
	deadline := time.Now().Add(2 * time.Second)
	for p.OpenWatches() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d watches still open 2s after Execute returned", p.OpenWatches())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCancelOnEveryExit(t *testing.T) {
	cases := []struct {
		name     string
		rule     *testenv.Match
		action   testenv.Action
		args     []string
		wantCode int
		// noWatches is set where the run fails before any watch can open.
		noWatches bool
		// classic turns WatchList off, so a plain WATCH follows the LIST.
		classic bool
		// bounded means Execute must return within 2s of the 1s deadline.
		bounded bool
		// setup adds rules beyond rule; warn is a substring stderr must contain.
		setup func(t *testing.T, p *testenv.Proxy)
		warn  string
	}{
		{name: "success", wantCode: 0},
		// A watch fails after the LIST succeeded: version warns and exits 0.
		{name: "failure-after-watches-open", classic: true, setup: failControllerPodWatch, warn: "Warning: pods: failed", wantCode: 0},
		{name: "error", noWatches: true, rule: &testenv.Match{Kind: testenv.KindDiscovery, Resource: "*"}, action: testenv.Action{Status: http.StatusInternalServerError}, wantCode: 1},
		{name: "timeout-discovery", noWatches: true, bounded: true, rule: &testenv.Match{Kind: testenv.KindDiscovery, Resource: "*"}, action: testenv.Action{Delay: time.Hour},
			args: []string{"--request-timeout", "1s"}, wantCode: 1},
		// A core input held past the deadline makes version warn, not fail (design §4.1).
		{name: "timeout-core-input", rule: &testenv.Match{Kind: testenv.KindAcquire, Resource: "deployments.apps"}, action: testenv.Action{Delay: time.Hour},
			args: []string{"--request-timeout", "1s"}, wantCode: 0, bounded: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.classic {
				testenv.ClassicWatch(t)
			}
			env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
			if tc.rule != nil {
				env.Proxies[0].Rule(*tc.rule, tc.action)
			}
			if tc.setup != nil {
				tc.setup(t, env.Proxies[0])
			}
			r := runCmd(t, env, append([]string{"version"}, tc.args...)...)
			if r.Code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", r.Code, tc.wantCode, r.Stderr)
			}
			if tc.warn != "" && !strings.Contains(r.Stderr, tc.warn) {
				t.Fatalf("stderr = %q, want it to contain %q", r.Stderr, tc.warn)
			}
			if tc.bounded && r.Took > 2*time.Second {
				t.Errorf("returned after %v, want within 2s of start", r.Took)
			}
			if tc.noWatches {
				if n := env.Proxies[0].WatchesSeen(); n != 0 {
					t.Errorf("%d watches opened, want none", n)
				}
				return
			}
			waitNoWatches(t, env.Proxies[0])
		})
	}
}

// failControllerPodWatch answers the controller Pod watch with a 500 after
// its LIST, and holds HTTPRoutes until the Pod relist shows the 500 was handled.
func failControllerPodWatch(t *testing.T, p *testenv.Proxy) {
	sel := install.UpstreamDetector{}.ControllerPodSelector().String()
	p.Rule(testenv.Match{Kind: testenv.KindWatch, Resource: "pods", LabelSelector: sel}, testenv.Action{HoldWatchThenStatus: http.StatusInternalServerError})
	lists := p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: sel}, testenv.Action{})
	release := make(chan struct{})
	p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "httproutes.gateway.networking.k8s.io"}, testenv.Action{Until: release})
	go func() {
		defer close(release)
		// The reflector relists only after its failed watch call recorded the error.
		for lists.N() < 2 {
			select {
			case <-t.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
}

// TestReturnAtDeadline holds a request open for an hour; Execute must return
// within 1s of the 1s deadline. Discovery is held, so version fails; a held
// core input only warns (see TestCancelOnEveryExit).
func TestReturnAtDeadline(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	hits := env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindDiscovery, Resource: "*"}, testenv.Action{Delay: time.Hour})
	r := runCmd(t, env, "version", "--request-timeout", "1s")
	if r.Code != 1 {
		t.Errorf("exit %d, want 1; stderr: %s", r.Code, r.Stderr)
	}
	if r.Took > 2*time.Second {
		t.Errorf("returned after %v, want within 2s of start", r.Took)
	}
	if hits.N() == 0 {
		t.Error("the delayed request was never made")
	}
}

// settledConns returns the proxy's open connection count once it stops
// changing for 300ms, so requests still finishing do not skew it.
func settledConns(p *testenv.Proxy) int {
	last, since := p.OpenConns(), time.Now()
	for time.Since(since) < 300*time.Millisecond {
		time.Sleep(20 * time.Millisecond)
		if n := p.OpenConns(); n != last {
			last, since = n, time.Now()
		}
	}
	return last
}

func TestNoAccumulation(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.HealthyFixture}})
	first, firstConns := 0, 0
	for i := range 20 {
		if r := runCmd(t, env, "version"); r.Code != 0 {
			t.Fatalf("run %d: exit %d, stderr: %s", i, r.Code, r.Stderr)
		}
		if i == 0 {
			first = runtime.NumGoroutine()
			firstConns = settledConns(env.Proxies[0])
		}
	}
	waitNoWatches(t, env.Proxies[0])
	t.Logf("open connections: after 1 run %d, after 20 runs %d", firstConns, env.Proxies[0].OpenConns())
	if n := settledConns(env.Proxies[0]); n > firstConns {
		t.Errorf("open connections after 20 runs = %d, after 1 run = %d", n, firstConns)
	}
	// Goroutine count is supplementary evidence; the open-watch count is the assertion.
	if n := runtime.NumGoroutine(); n > first+5 {
		t.Errorf("goroutines after 20 runs = %d, after 1 run = %d", n, first)
	}
}

// forbiddenSnellius reports whether pkg is the Snellius package sub or below it.
func forbiddenSnellius(pkg, sub string) bool {
	p := "github.com/DuncanDoyle/snellius/" + sub
	return pkg == p || strings.HasPrefix(pkg, p+"/")
}

// TestBinaryDeps keeps the Snellius server (pkg/app), terminal UI libraries and
// xdsview outside the packages kgwctl uses, and test helpers, out of the binary. pkg/api is allowed
// transitively (pkg/extension imports it); see TestNoDirectServerImports.
func TestBinaryDeps(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./cmd/kgwctl", "./examples/downstream")
	cmd.Dir = "../.." // module root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if strings.HasPrefix(pkg, "sigs.k8s.io/controller-runtime") ||
			forbiddenSnellius(pkg, "pkg/app") ||
			pkg == "github.com/DuncanDoyle/kgwctl/internal/proxyview/proxyviewtest" ||
			strings.HasPrefix(pkg, "github.com/DuncanDoyle/kgateway-ui") ||
			strings.HasPrefix(pkg, "github.com/charmbracelet/") ||
			strings.HasPrefix(pkg, "github.com/muesli/") ||
			forbiddenXdsview(pkg) {
			t.Errorf("binary depends on %s", pkg)
		}
	}
}

// forbiddenXdsview reports whether pkg is an xdsview package outside the
// pkg/envoy core kgwctl may use.
func forbiddenXdsview(pkg string) bool {
	rest, ok := strings.CutPrefix(pkg, "github.com/DuncanDoyle/xdsview/")
	if !ok {
		return false
	}
	switch rest {
	case "pkg/envoy/parser", "pkg/envoy/chain", "pkg/envoy/model", "pkg/envoy/render", "pkg/envoy/provenance", "pkg/adapter/kgateway":
		return false
	}
	return true
}

// TestNoDirectServerImports checks that no kgwctl package imports Snellius
// pkg/api or pkg/app itself, tests included.
func TestNoDirectServerImports(t *testing.T) {
	cmd := exec.Command("go", "list", "-test", "-f", `{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}`, "./...")
	cmd.Dir = "../.." // module root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		for _, imp := range f[1:] {
			if forbiddenSnellius(imp, "pkg/app") || forbiddenSnellius(imp, "pkg/api") {
				t.Errorf("%s imports %s directly", f[0], imp)
			}
		}
	}
}

// TestExecPluginHangsPastDeadline: client-go runs exec credential plugins with
// no context, so the command must stop waiting for one at its deadline.
func TestExecPluginHangsPastDeadline(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{})
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "hang.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho $$ > "+pidFile+"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Stop the plugin this test started, by its PID.
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	// client-go reads user credentials only for TLS servers, so a TLS front sits before the proxy.
	target, err := url.Parse(env.Proxies[0].URL())
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(target))
	t.Cleanup(front.Close)
	kc, err := clientcmd.LoadFromFile(env.Kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range kc.Clusters {
		c.Server = front.URL
		c.CertificateAuthorityData = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: front.Certificate().Raw})
	}
	for _, ai := range kc.AuthInfos {
		ai.Exec = &clientcmdapi.ExecConfig{APIVersion: "client.authentication.k8s.io/v1", Command: script, InteractiveMode: clientcmdapi.NeverExecInteractiveMode}
	}
	execEnv := *env
	execEnv.Kubeconfig = filepath.Join(dir, "kubeconfig")
	if err := clientcmd.WriteToFile(*kc, execEnv.Kubeconfig); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version"}, {"get", "gw", "-A"}} {
		r := runCmd(t, &execEnv, append(args, "--request-timeout", "1s")...)
		if r.Code != 1 || r.Stdout != "" {
			t.Errorf("%v: exit %d, stdout %q; want 1 and empty", args, r.Code, r.Stdout)
		}
		if r.Stderr != "Error: timed out during discovery\n" {
			t.Errorf("%v: stderr = %q, want the discovery timeout", args, r.Stderr)
		}
		if r.Took > 2*time.Second {
			t.Errorf("%v: returned after %v, want within 2s of start", args, r.Took)
		}
	}
	// proxy dump and routes are exit 2: they could not read the dump (phase 3 design §3.3).
	for _, sub := range []string{"dump", "routes"} {
		r := runCmd(t, &execEnv, "proxy", sub, "http", "-n", "kgateway-system", "--request-timeout", "1s")
		if r.Code != 2 || r.Stdout != "" {
			t.Errorf("proxy %s: exit %d, stdout %q; want 2 and empty", sub, r.Code, r.Stdout)
		}
		if !strings.Contains(r.Stderr, "--request-timeout 1s") {
			t.Errorf("proxy %s: stderr = %q, want the deadline named", sub, r.Stderr)
		}
		if r.Took > 2*time.Second {
			t.Errorf("proxy %s: returned after %v, want within 2s of start", sub, r.Took)
		}
	}
	// check is exit 2: it could not check (design §3.4).
	for _, args := range [][]string{{"check"}, {"check", "--live", "--timeout", "1m"}} {
		r := runCmd(t, &execEnv, append(args, "--request-timeout", "1s")...)
		if r.Code != 2 || r.Stdout != "" {
			t.Errorf("%v: exit %d, stdout %q; want 2 and empty", args, r.Code, r.Stdout)
		}
		if !strings.Contains(r.Stderr, "discovery did not finish") {
			t.Errorf("%v: stderr = %q, want the discovery timeout", args, r.Stderr)
		}
		if r.Took > 2*time.Second {
			t.Errorf("%v: returned after %v, want within 2s of start", args, r.Took)
		}
	}
}
