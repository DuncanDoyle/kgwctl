package app_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

const (
	idleGateway   = "testdata/proxy/idle-gateway.yaml"
	readerBinding = "testdata/proxy/reader-binding.yaml"
	rbacYAML      = "../../docs/rbac.yaml"
	// waitBound is a failsafe for channel waits, never a pacing delay.
	waitBound = 10 * time.Second
)

// dumpArgs dumps the check fixture's Gateway, which has one Ready replica.
var dumpArgs = []string{"proxy", "dump", "http", "-n", "kgateway-system"}

// fakeDialer serves h in place of a port-forward to the admin port.
type fakeDialer struct{ srv *httptest.Server }

func newFakeDialer(t *testing.T, h http.HandlerFunc) fakeDialer {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return fakeDialer{srv: srv}
}

func (d fakeDialer) Dial(context.Context, types.NamespacedName, int) (io.ReadWriteCloser, func(), error) {
	c, err := net.Dial("tcp", d.srv.Listener.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	return c, func() {}, nil
}

// runProxy runs the root command with h's dialer against kubeconfig.
func runProxy(t *testing.T, kubeconfig string, h app.ProxyTestHooks, args ...string) apptest.Result {
	t.Helper()
	var out, errb bytes.Buffer
	root := app.NewRootWithProxyHooks(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow}, h)
	start := time.Now()
	code := apptest.Run(root, append([]string{"--kubeconfig", kubeconfig}, args...)...)
	return apptest.Result{Code: code, Stdout: out.String(), Stderr: errb.String(), Took: time.Since(start)}
}

func TestProxyDumpStreams(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	// 3 MiB of arbitrary bytes: streamed unchanged, with no size cap.
	body := make([]byte, 3<<20)
	for i := range body {
		body[i] = byte(rand.IntN(256))
	}
	paths := make(chan string, 4)
	d := newFakeDialer(t, func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.RequestURI()
		_, _ = w.Write(body)
	})
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{Dialer: d}, dumpArgs...)
	if r.Code != 0 || r.Stderr != "" {
		t.Fatalf("exit %d, stderr %q; want 0 and empty", r.Code, r.Stderr)
	}
	if !bytes.Equal([]byte(r.Stdout), body) {
		t.Fatalf("stdout differs from the dump (%d bytes, want %d)", len(r.Stdout), len(body))
	}
	if len(paths) != 1 {
		t.Fatalf("got %d requests, want 1", len(paths))
	}
	if p := <-paths; p != "/config_dump" {
		t.Fatalf("request = %q, want /config_dump", p)
	}
}

func TestProxyDumpWriteError(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	d := newFakeDialer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	var errb bytes.Buffer
	root := app.NewRootWithProxyHooks(app.Config{Build: apptest.TestBuild, Out: failWriter{}, Err: &errb, Now: apptest.TestNow}, app.ProxyTestHooks{Dialer: d})
	code := apptest.Run(root, append([]string{"--kubeconfig", env.Kubeconfig}, dumpArgs...)...)
	if code != 2 || !strings.Contains(errb.String(), "write config dump") {
		t.Fatalf("exit %d, stderr %q; want 2 and a write error", code, errb.String())
	}
}

func TestProxyDumpNoGatewayArg(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{})
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{}, "proxy", "dump")
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty", r.Code, r.Stdout)
	}
	if !strings.Contains(r.Stderr, "Gateway") || !strings.Contains(r.Stderr, "Usage:") {
		t.Fatalf("stderr = %q, want a usage error naming the Gateway", r.Stderr)
	}
}

// TestProxyUsage: bare proxy prints help; a mistyped subcommand or a malformed
// dump flag is a usage error (exit 2) with nothing on stdout.
func TestProxyUsage(t *testing.T) {
	// No cluster is reached: parsing fails before the kubeconfig is read.
	const kc = "unused-kubeconfig"
	bare := runProxy(t, kc, app.ProxyTestHooks{}, "proxy")
	if bare.Code != 0 || !strings.Contains(bare.Stdout, "dump") || !strings.Contains(bare.Stdout, "routes") || bare.Stderr != "" {
		t.Errorf("proxy: exit %d, stdout %q, stderr %q; want 0 and help naming dump and routes", bare.Code, bare.Stdout, bare.Stderr)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "mistyped", args: []string{"proxy", "dupm"}, want: `unknown command "dupm"`},
		{name: "pod-no-value", args: []string{"proxy", "dump", "http", "--pod"}, want: "--pod"},
		{name: "unknown-flag", args: []string{"proxy", "dump", "http", "--bogus"}, want: "--bogus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runProxy(t, kc, app.ProxyTestHooks{}, tc.args...)
			if r.Code != 2 || r.Stdout != "" || !strings.Contains(r.Stderr, tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want 2, empty and %q", r.Code, r.Stdout, r.Stderr, tc.want)
			}
		})
	}
}

func TestProxyDumpNoReplica(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{idleGateway}})
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{}, "proxy", "dump", "idle", "-n", "kgateway-system")
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty", r.Code, r.Stdout)
	}
	if !strings.Contains(r.Stderr, "kgateway-system/idle") || !strings.Contains(r.Stderr, "--pod") {
		t.Fatalf("stderr = %q, want the Gateway and --pod", r.Stderr)
	}
}

func TestProxyDumpPortForwardForbidden(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "portforward"}, testenv.Action{Status: http.StatusForbidden})
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{}, dumpArgs...)
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty; stderr %q", r.Code, r.Stdout, r.Stderr)
	}
	for _, want := range []string{"create pods/portforward", "docs/rbac.yaml"} {
		if !strings.Contains(r.Stderr, want) {
			t.Errorf("stderr = %q, want %q", r.Stderr, want)
		}
	}
}

// TestProxyDumpForbiddenHint: a refused upgrade prints the RBAC hint, and the
// denial's body reaches no output.
func TestProxyDumpForbiddenHint(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	hits := env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "portforward"}, testenv.Action{Status: http.StatusForbidden})
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{}, dumpArgs...)
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty; stderr %q", r.Code, r.Stdout, r.Stderr)
	}
	if hits.N() == 0 {
		t.Fatal("no port-forward request reached the denial rule")
	}
	const hint = "needs create pods/portforward in namespace kgateway-system: see the kgwctl-proxy-portforward Role in docs/rbac.yaml"
	if !strings.Contains(r.Stderr, "\nport-forward to Pod kgateway-system/") || !strings.Contains(r.Stderr, hint) {
		t.Errorf("stderr = %q, want the RBAC hint", r.Stderr)
	}
	if strings.Contains(r.Stderr, "injected by testenv") {
		t.Errorf("stderr = %q, carries the denial's body", r.Stderr)
	}
}

func TestProxyDumpDeadline(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	d := newFakeDialer(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{Dialer: d}, append(dumpArgs, "--request-timeout", "300ms")...)
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty; stderr %q", r.Code, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "--request-timeout") {
		t.Errorf("stderr = %q, want the deadline named", r.Stderr)
	}
	if r.Took > 3*time.Second {
		t.Fatalf("returned after %v, want within 3s", r.Took)
	}
}

// holdPortForward makes env's proxy hold every pods/portforward request until the test ends.
func holdPortForward(t *testing.T, env *testenv.Env) *testenv.RuleHits {
	t.Helper()
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	return env.Proxies[0].Rule(testenv.Match{Resource: "pods", Subresource: "portforward"}, testenv.Action{Until: held})
}

// requireUpgradeAbandoned checks that the port-forward request arrived and its client went away.
func requireUpgradeAbandoned(t *testing.T, hits *testenv.RuleHits) {
	t.Helper()
	if hits.N() != 1 {
		t.Fatalf("port-forward requests = %d, want 1", hits.N())
	}
	select {
	case <-hits.ClientGone():
	case <-time.After(waitBound):
		t.Fatal("the stalled port-forward connection was never closed")
	}
}

func TestProxyDumpUpgradeHangs(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	hits := holdPortForward(t, env)
	r := runProxy(t, env.Kubeconfig, app.ProxyTestHooks{}, append(dumpArgs, "--request-timeout", "2s")...)
	if r.Code != 2 || r.Stdout != "" {
		t.Fatalf("exit %d, stdout %q; want 2 and empty; stderr %q", r.Code, r.Stdout, r.Stderr)
	}
	if r.Took > 5*time.Second {
		t.Fatalf("returned after %v, want within 5s", r.Took)
	}
	requireUpgradeAbandoned(t, hits)
}

func TestProxyDumpUpgradeHangsViaProxy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(t *testing.T) *tunnelProxy
	}{
		{name: "http-connect", start: startConnectProxy},
		{name: "socks5", start: startSOCKS5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
			hits := holdPortForward(t, env)
			tp := tc.start(t)
			kc := withProxyURL(t, env.Kubeconfig, tp.url)
			const timeout = 2 * time.Second
			r := runProxy(t, kc, app.ProxyTestHooks{}, append(dumpArgs, "--request-timeout", timeout.String())...)
			if r.Code != 2 || r.Stdout != "" {
				t.Fatalf("exit %d, stdout %q; want 2 and empty; stderr %q", r.Code, r.Stdout, r.Stderr)
			}
			if r.Took > timeout+3*time.Second {
				t.Fatalf("returned after %v, want within %v", r.Took, timeout+3*time.Second)
			}
			requireUpgradeAbandoned(t, hits)
			select {
			case <-tp.upgradeClosed:
			case <-time.After(waitBound):
				t.Fatal("the proxy never saw kgwctl close the port-forward tunnel")
			}
			if tp.tunnels() == 0 {
				t.Fatal("no request went through the proxy")
			}
		})
	}
}

// TestProxyDumpViaHTTPSProxy: with an https API server and an https proxy both
// signed by the kubeconfig's CA, discovery and the upgrade go through the
// proxy, and the stalled upgrade is torn down.
func TestProxyDumpViaHTTPSProxy(t *testing.T) {
	env := apptest.NewEnv(t, testenv.Options{Fixtures: []string{apptest.CheckInstall}})
	hits := holdPortForward(t, env)
	caPEM, serverTLS := testCA(t)
	front, upgradeClosed := startTLSFront(t, env, serverTLS)
	tp := startConnectProxyTLS(t, serverTLS)
	kc := withCluster(t, env.Kubeconfig, func(c *clientcmdapi.Cluster) {
		c.Server, c.ProxyURL, c.CertificateAuthorityData = front, tp.url, caPEM
	})
	const timeout = 2 * time.Second
	r := runProxy(t, kc, app.ProxyTestHooks{}, append(dumpArgs, "--request-timeout", timeout.String())...)
	if r.Code != 2 || r.Stdout != "" || !strings.Contains(r.Stderr, "--request-timeout") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 2, empty and the deadline named", r.Code, r.Stdout, r.Stderr)
	}
	requireUpgradeAbandoned(t, hits)
	select {
	case <-upgradeClosed:
	case <-time.After(waitBound):
		t.Fatal("the API server never saw kgwctl close the port-forward connection")
	}
	if tp.tunnels() == 0 {
		t.Fatal("no request went through the proxy")
	}
}

// startTLSFront serves env's API over TLS. The channel closes once a
// connection that carried a port-forward request is closed.
func startTLSFront(t *testing.T, env *testenv.Env, serverTLS *tls.Config) (string, <-chan struct{}) {
	t.Helper()
	target, err := url.Parse(env.Proxies[0].URL())
	if err != nil {
		t.Fatal(err)
	}
	type flagKey struct{}
	closed := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	upgrades := map[net.Conn]bool{}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }, FlushInterval: -1}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/portforward") {
			mu.Lock()
			upgrades[r.Context().Value(flagKey{}).(net.Conn)] = true
			mu.Unlock()
		}
		rp.ServeHTTP(w, r)
	}))
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, flagKey{}, c)
	}
	srv.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if s != http.StateClosed {
			return
		}
		mu.Lock()
		up := upgrades[c]
		mu.Unlock()
		if up {
			once.Do(func() { close(closed) })
		}
	}
	srv.TLS = serverTLS
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL, closed
}

// testCA returns a new CA's PEM and a server TLS config for 127.0.0.1 signed by it.
func testCA(t *testing.T) ([]byte, *tls.Config) {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	caKey, leafKey := key(), key()
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kgwctl test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(crand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "proxy"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(crand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		&tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
}

// TestCheckAsReader: the kgwctl-reader ClusterRole from docs/rbac.yaml alone serves check.
func TestCheckAsReader(t *testing.T) {
	env := apptest.CheckEnv(t, apptest.CheckInstall, apptest.CheckController, checkRouteBroken, rbacYAML, readerBinding)
	admin := apptest.RunCheck(t, env, apptest.StatsRegistry(apptest.FakeStats{}), apptest.FastHooks(apptest.MetricsScraper{}), "check")
	reader := *env
	reader.Kubeconfig = env.AsUser(t, "kgwctl-test-reader")
	r := apptest.RunCheck(t, &reader, apptest.StatsRegistry(apptest.FakeStats{}), apptest.FastHooks(apptest.MetricsScraper{}), "check")
	if admin.Code != 1 || !strings.Contains(admin.Stdout, "KGWUI-013") {
		t.Fatalf("admin run: exit %d, want 1 with KGWUI-013\n%s", admin.Code, admin.Stdout)
	}
	if r.Code != admin.Code || r.Stderr != "" {
		t.Fatalf("reader run: exit %d, stderr %q; want %d and empty", r.Code, r.Stderr, admin.Code)
	}
	if got, want := normalizeTimes(r.Stdout), normalizeTimes(admin.Stdout); got != want {
		t.Fatalf("reader report differs from admin's\n--- reader ---\n%s\n--- admin ---\n%s", got, want)
	}
	// The scrapers above are faked, so ask the API server what the reader may do.
	requireAccess(t, reader.Kubeconfig, "get", "proxy", true)
	requireAccess(t, reader.Kubeconfig, "create", "portforward", false)
}

// requireAccess checks with a SelfSubjectAccessReview whether kubeconfig's user
// may verb pods/sub in kgateway-system.
func requireAccess(t *testing.T, kubeconfig, verb, sub string, want bool) {
	t.Helper()
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	review := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{
		ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: "kgateway-system", Verb: verb, Resource: "pods", Subresource: sub},
	}}
	got, err := kc.AuthorizationV1().SelfSubjectAccessReviews().Create(t.Context(), review, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.Allowed != want {
		t.Fatalf("reader %s pods/%s: allowed = %t, want %t (%s)", verb, sub, got.Status.Allowed, want, got.Status.Reason)
	}
}

// withProxyURL copies kubeconfig with every cluster's proxy-url set to proxyURL.
func withProxyURL(t *testing.T, kubeconfig, proxyURL string) string {
	t.Helper()
	return withCluster(t, kubeconfig, func(c *clientcmdapi.Cluster) { c.ProxyURL = proxyURL })
}

// withCluster copies kubeconfig with edit applied to every cluster.
func withCluster(t *testing.T, kubeconfig string, edit func(*clientcmdapi.Cluster)) string {
	t.Helper()
	kc, err := clientcmd.LoadFromFile(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range kc.Clusters {
		edit(c)
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*kc, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// tunnelProxy is a test proxy between kgwctl and the API server. It closes
// upgradeClosed once the client closes a tunnel that carried a port-forward.
type tunnelProxy struct {
	url           string
	upgradeClosed chan struct{}
	once          sync.Once
	mu            sync.Mutex
	conns         []net.Conn
	n             int
}

func newTunnelProxy(t *testing.T) (*tunnelProxy, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tp := &tunnelProxy{upgradeClosed: make(chan struct{})}
	t.Cleanup(func() {
		_ = ln.Close()
		tp.mu.Lock()
		defer tp.mu.Unlock()
		for _, c := range tp.conns {
			_ = c.Close()
		}
	})
	return tp, ln
}

func (tp *tunnelProxy) track(c net.Conn) {
	tp.mu.Lock()
	tp.conns = append(tp.conns, c)
	tp.mu.Unlock()
}

func (tp *tunnelProxy) tunnels() int {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	return tp.n
}

// pipe relays client (with any bytes already buffered in br) to target. It never
// closes client itself, so a finished client→target copy means the client closed.
func (tp *tunnelProxy) pipe(client net.Conn, br *bufio.Reader, target string) {
	up, err := net.Dial("tcp", target)
	if err != nil {
		_ = client.Close()
		return
	}
	tp.track(up)
	tp.mu.Lock()
	tp.n++
	tp.mu.Unlock()
	go func() { _, _ = io.Copy(client, up) }()
	// Plain HTTP inside the tunnel: the request line shows a port-forward.
	first := make([]byte, 4096)
	n, err := br.Read(first)
	if n > 0 {
		_, _ = up.Write(first[:n])
	}
	upgrade := bytes.Contains(first[:n], []byte("/portforward"))
	if err == nil {
		_, _ = io.Copy(up, br)
	}
	_ = up.Close()
	if upgrade {
		tp.once.Do(func() { close(tp.upgradeClosed) })
	}
}

// startConnectProxy serves HTTP CONNECT tunnels and plain forward-proxy requests.
func startConnectProxy(t *testing.T) *tunnelProxy { return startConnectProxyTLS(t, nil) }

// startConnectProxyTLS is startConnectProxy, served over TLS when serverTLS is set.
func startConnectProxyTLS(t *testing.T, serverTLS *tls.Config) *tunnelProxy {
	tp, ln := newTunnelProxy(t)
	tp.url = "http://" + ln.Addr().String()
	if serverTLS != nil {
		tp.url = "https://" + ln.Addr().String()
		ln = tls.NewListener(ln, serverTLS)
	}
	forward := &httputil.ReverseProxy{Rewrite: func(*httputil.ProxyRequest) {}, FlushInterval: -1}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			forward.ServeHTTP(w, r)
			return
		}
		c, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		tp.track(c)
		_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		tp.pipe(c, brw.Reader, r.Host)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return tp
}

// startSOCKS5 serves SOCKS5 CONNECT without authentication (RFC 1928).
func startSOCKS5(t *testing.T) *tunnelProxy {
	tp, ln := newTunnelProxy(t)
	tp.url = "socks5://" + ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			tp.track(c)
			go func() {
				br := bufio.NewReader(c)
				target, err := socksHandshake(br, c)
				if err != nil {
					_ = c.Close()
					return
				}
				tp.pipe(c, br, target)
			}()
		}
	}()
	return tp
}

func socksHandshake(br *bufio.Reader, w io.Writer) (string, error) {
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 5 {
		return "", errors.New("bad greeting")
	}
	if _, err := io.ReadFull(br, make([]byte, hdr[1])); err != nil {
		return "", err
	}
	if _, err := w.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(br, req); err != nil || req[1] != 1 {
		return "", errors.New("bad request")
	}
	var host string
	switch req[3] {
	case 1:
		ip := make([]byte, 4)
		if _, err := io.ReadFull(br, ip); err != nil {
			return "", err
		}
		host = net.IP(ip).String()
	case 3:
		l, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		name := make([]byte, l)
		if _, err := io.ReadFull(br, name); err != nil {
			return "", err
		}
		host = string(name)
	default:
		return "", errors.New("unsupported address type")
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(br, port); err != nil {
		return "", err
	}
	if _, err := w.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), nil
}
