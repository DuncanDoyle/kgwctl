package app_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/snellius/pkg/install"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/print"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

const skewFixture = "../testenv/testdata/skew.yaml"

// runCmd runs the root command with args against env's kubeconfig.
func runCmd(t *testing.T, env *testenv.Env, args ...string) apptest.Result {
	t.Helper()
	var out, errb bytes.Buffer
	root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
	start := time.Now()
	code := apptest.Run(root, append([]string{"--kubeconfig", env.Kubeconfig}, args...)...)
	return apptest.Result{Code: code, Stdout: out.String(), Stderr: errb.String(), Took: time.Since(start)}
}

func TestVersion(t *testing.T) {
	proxySel := testenv.ProxyPodSelector(extension.New())
	ctrlSel := install.UpstreamDetector{}.ControllerPodSelector().String()
	cases := []struct {
		name     string
		fixtures []string
		rules    func(p *testenv.Proxy)
		args     []string
		// warn is a substring stderr must contain; "" means stderr must be empty.
		warn string
		// noRequests means the cluster must see no request.
		noRequests bool
	}{
		{name: "skew", fixtures: []string{apptest.HealthyFixture, skewFixture}},
		{name: "two-installs", fixtures: []string{apptest.TwoInstalls}},
		{name: "two-installs-pinned", fixtures: []string{apptest.TwoInstalls}, args: []string{"--install", "kgw-a/kgateway"}},
		{name: "proxy-pods-delayed", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: proxySel}, testenv.Action{Delay: 300 * time.Millisecond})
		}},
		{name: "proxy-pods-past-deadline", fixtures: []string{apptest.HealthyFixture, skewFixture}, args: []string{"--request-timeout", "1s"},
			rules: func(p *testenv.Proxy) {
				p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: proxySel}, testenv.Action{Delay: 5 * time.Second})
			}, warn: "Warning: proxy pods: loading"},
		{name: "pods-denied", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: proxySel}, testenv.Action{Status: http.StatusForbidden})
		}, warn: "Warning: proxy pods: denied"},
		{name: "crds-delayed", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.CRDsResource}, testenv.Action{Delay: 300 * time.Millisecond})
		}},
		{name: "crds-denied", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: apptest.CRDsResource}, testenv.Action{Status: http.StatusForbidden})
		}, warn: "Warning: " + apptest.CRDsResource + ": denied"},
		{name: "gateways-denied", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "gateways.gateway.networking.k8s.io"}, testenv.Action{Status: http.StatusForbidden})
		}, warn: "Warning: gateways.gateway.networking.k8s.io: denied"},
		{name: "controller-pods-denied", fixtures: []string{apptest.HealthyFixture, skewFixture}, rules: func(p *testenv.Proxy) {
			p.Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: ctrlSel}, testenv.Action{Status: http.StatusForbidden})
		}, warn: "Warning: pods: denied"},
		{name: "client-only", args: []string{"--client"}, noRequests: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := apptest.NewEnv(t, testenv.Options{Fixtures: tc.fixtures})
			if tc.rules != nil {
				tc.rules(env.Proxies[0])
			}
			for _, format := range []string{"text", "json", "yaml"} {
				t.Run(format, func(t *testing.T) {
					args := append([]string{"version", "-o", format}, tc.args...)
					r := runCmd(t, env, args...)
					if r.Code != 0 {
						t.Fatalf("exit %d, stderr: %s", r.Code, r.Stderr)
					}
					if tc.warn == "" && r.Stderr != "" {
						t.Errorf("stderr = %q, want empty", r.Stderr)
					}
					if tc.warn != "" && !strings.Contains(r.Stderr, tc.warn) {
						t.Errorf("stderr = %q, want it to contain %q", r.Stderr, tc.warn)
					}
					// Library log lines never reach the user; only warnings do.
					for _, l := range strings.Split(strings.TrimSuffix(r.Stderr, "\n"), "\n") {
						if l != "" && !strings.HasPrefix(l, "Warning: ") {
							t.Errorf("stderr line %q is not a warning", l)
						}
					}
					if strings.Contains(r.Stdout, "Warning") {
						t.Errorf("stdout carries a warning: %q", r.Stdout)
					}
					if format == "json" {
						var env struct {
							SchemaVersion, Kind string
							Item                json.RawMessage
						}
						if err := json.Unmarshal([]byte(r.Stdout), &env); err != nil {
							t.Fatalf("stdout is not JSON: %v", err)
						}
						if env.SchemaVersion != print.SchemaVersion || env.Kind != "Version" || len(env.Item) == 0 {
							t.Errorf("envelope = %+v", env)
						}
					}
					apptest.Golden(t, "version", tc.name+"."+format, r.Stdout)
				})
			}
			if tc.noRequests {
				if reqs := env.Proxies[0].Requests(); len(reqs) != 0 {
					t.Errorf("--client sent requests: %v", reqs)
				}
			}
		})
	}
}

func TestVersionHangingClusterTimesOut(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{})
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindDiscovery, Resource: "*"}, testenv.Action{Delay: 30 * time.Second})
	r := runCmd(t, env, "version", "--request-timeout", "1s")
	if r.Code != 1 {
		t.Fatalf("exit %d, want 1; stdout %q", r.Code, r.Stdout)
	}
	if r.Took > 2500*time.Millisecond {
		t.Errorf("took %v, want about 1s", r.Took)
	}
	// Discovery is the stalled stage, so the error names it.
	if r.Stderr != "Error: timed out during discovery\n" {
		t.Errorf("stderr = %q, want the discovery timeout", r.Stderr)
	}
	if r.Stdout != "" {
		t.Errorf("stdout = %q, want empty", r.Stdout)
	}
}

// TestVersionInstallNotDetected: --install follows R16 as in get and describe.
func TestVersionInstallNotDetected(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.TwoInstalls}})
	for _, format := range []string{"text", "json", "yaml"} {
		r := runCmd(t, env, "version", "-o", format, "--install", "kgw-x/nope")
		if r.Code != 1 || r.Stdout != "" || r.Stderr != "Error: install \"kgw-x/nope\" not detected\n" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 1 and the get error", format, r.Code, r.Stdout, r.Stderr)
		}
	}
	// With ownership unreadable, it warns and reports every install.
	ctrlSel := install.UpstreamDetector{}.ControllerPodSelector().String()
	env.Proxies[0].Rule(testenv.Match{Kind: testenv.KindAcquire, Resource: "pods", LabelSelector: ctrlSel}, testenv.Action{Status: http.StatusForbidden})
	r := runCmd(t, env, "version", "--install", "kgw-x/nope")
	if r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Stderr)
	}
	if strings.Count(r.Stdout, "Install: ") != 2 {
		t.Errorf("stdout = %q, want both installs", r.Stdout)
	}
	if !strings.Contains(r.Stderr, `Warning: install "kgw-x/nope" not detected`) {
		t.Errorf("stderr = %q, want the --install warning", r.Stderr)
	}
}

func TestVersionUnknownContext(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{})
	r := runCmd(t, env, "version", "--context", "no-such-context")
	if r.Code != 1 {
		t.Fatalf("exit %d, want 1", r.Code)
	}
	if !strings.Contains(r.Stderr, "no-such-context") {
		t.Errorf("stderr = %q, want it to name the context", r.Stderr)
	}
	if r.Stdout != "" {
		t.Errorf("stdout = %q, want empty", r.Stdout)
	}
}

func TestVersionInvalidOutput(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{})
	r := runCmd(t, env, "version", "--client", "-o", "table")
	if r.Code != 1 || !strings.Contains(r.Stderr, "table") || r.Stdout != "" {
		t.Errorf("exit %d, stderr %q, stdout %q", r.Code, r.Stderr, r.Stdout)
	}
}
