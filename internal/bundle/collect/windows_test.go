package collect_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/collect"
	"github.com/DuncanDoyle/kgwctl/internal/proxydump"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	"github.com/DuncanDoyle/kgwctl/internal/view"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// phaseClock is a writer clock that the test's transport, server and dialer
// move; reading it does not advance it.
type phaseClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *phaseClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *phaseClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

var w0 = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

// stamp is request i's time at phase k: 1 sent, 2 body read, 3 body closed.
func stamp(i, k int) time.Time { return w0.Add(time.Duration(i*10+k) * time.Second) }

// phasedTransport moves the clock to phase 1 as request i is sent, to phase
// 2 as its body is first read and to phase 3 when the body is closed, after it
// was decoded. It runs one request at a time, from its send to its close, so
// concurrent requests keep their phases.
type phasedTransport struct {
	next  http.RoundTripper
	c     *phaseClock
	gate  sync.Mutex
	mu    sync.Mutex
	paths []string
}

func (p *phasedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	p.gate.Lock()
	p.mu.Lock()
	i := len(p.paths)
	p.paths = append(p.paths, req.URL.Path)
	p.mu.Unlock()
	p.c.set(stamp(i, 1))
	resp, err := p.next.RoundTrip(req)
	if err != nil {
		p.gate.Unlock()
		return resp, err
	}
	var once sync.Once
	resp.Body = &closeHook{ReadCloser: resp.Body, first: func() { p.c.set(stamp(i, 2)) }, close: func() {
		once.Do(func() { p.c.set(stamp(i, 3)); p.gate.Unlock() })
	}}
	return resp, nil
}

// last is the number of the last request.
func (p *phasedTransport) last() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.paths) - 1
}

// index is the request number of path; the requests are sequential.
func (p *phasedTransport) index(t *testing.T, path string) int {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, q := range p.paths {
		if q == path {
			return i
		}
	}
	t.Fatalf("no request to %s in %v", path, p.paths)
	return -1
}

type closeHook struct {
	io.ReadCloser
	read         sync.Once
	first, close func()
}

func (h *closeHook) Read(p []byte) (int, error) {
	h.read.Do(h.first)
	return h.ReadCloser.Read(p)
}

func (h *closeHook) Close() error {
	h.close()
	return h.ReadCloser.Close()
}

// clockedRun runs cs through the real writer on clock c.
func clockedRun(t *testing.T, c *phaseClock, env pb.Env, cs ...pb.Collector) ib.Manifest {
	t.Helper()
	l, err := ib.DefaultLimits(ib.MinSize)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ib.NewSpool(t.TempDir(), l.RAM, l.MaxSize)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := ib.NewWriter(ib.Stdout(&buf), sp, "kgwctl-bundle-test", l, redact.Options{}, "", c.now)
	m, err := ib.Run(context.Background(), cs, env, w, ib.Manifest{}, ib.RunOptions{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const (
	deploymentPath = "/apis/apps/v1/namespaces/kgateway-system/deployments/kgateway"
	missingPath    = "/apis/apps/v1/namespaces/kgateway-system/deployments/missing"
	classesPath    = "/apis/gateway.networking.k8s.io/v1/gatewayclasses"
)

// TestGetAndListWindowsAtTransport: a GET's and a LIST's read window run from
// the request sent to the last body byte, not from before the request or to
// after client-go decoded the body; a failed GET's error record keeps its window.
func TestGetAndListWindowsAtTransport(t *testing.T) {
	c := &phaseClock{t: w0}
	pt := &phasedTransport{c: c}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case deploymentPath:
			_, _ = io.WriteString(w, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"kgateway","namespace":"kgateway-system","uid":"d1"}}`)
		case classesPath:
			_, _ = io.WriteString(w, `{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClassList","metadata":{},`+
				`"items":[{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClass","metadata":{"name":"gc","uid":"g1"}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := ib.Observe(ib.Guard(&rest.Config{Host: srv.URL}))
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { pt.next = rt; return pt })
	d, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env := pb.Env{Dynamic: d, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second,
		Scope: pb.Scope{Installs: []pb.Install{{Namespace: "kgateway-system", Deployment: "kgateway"}, {Namespace: "kgateway-system", Deployment: "missing"}}}}
	m := clockedRun(t, c, env, collect.Install())

	for p, req := range map[string]string{"install/kgateway-system/kgateway.yaml": deploymentPath, "install/kgateway-system/missing.yaml": missingPath} {
		i := pt.index(t, req)
		if got, want := manifestItem(t, m, p).Observed, (kgwbundle.Observed{Start: stamp(i, 1), End: stamp(i, 2)}); got != want {
			t.Errorf("%s window %+v, want %+v", p, got, want)
		}
	}
	i := pt.index(t, classesPath)
	for _, o := range m.Lists {
		if o.Resource == "gatewayclasses" && o.Observed != (kgwbundle.Observed{Start: stamp(i, 1), End: stamp(i, 2)}) {
			t.Errorf("gatewayclasses outcome window %+v, want request %d's", o.Observed, i)
		}
	}
}

// phasedDialer opens tunnel i at phase 1 and moves the clock to phase 2 as
// the admin port starts its reply.
type phasedDialer struct {
	d  proxydump.Dialer
	c  *phaseClock
	mu sync.Mutex
	n  int
}

func (p *phasedDialer) Dial(ctx context.Context, pod types.NamespacedName, port int) (io.ReadWriteCloser, func(), error) {
	p.mu.Lock()
	i := p.n
	p.n++
	p.mu.Unlock()
	conn, stop, err := p.d.Dial(ctx, pod, port)
	if err != nil {
		return conn, stop, err
	}
	p.c.set(stamp(i, 1)) // the tunnel is open
	return &phasedConn{ReadWriteCloser: conn, reply: func() { p.c.set(stamp(i, 2)) }, done: func() { p.c.set(stamp(i, 3)) }}, stop, nil
}

// phasedConn moves the clock to phase 2 as the reply starts and to phase 3
// when the tunnel is closed.
type phasedConn struct {
	io.ReadWriteCloser
	once  sync.Once
	reply func()
	done  func()
}

func (c *phasedConn) Read(p []byte) (int, error) {
	c.once.Do(c.reply)
	return c.ReadWriteCloser.Read(p)
}

func (c *phasedConn) Close() error {
	c.done()
	return c.ReadWriteCloser.Close()
}

// TestProxyAdminWindowAtRequest: an admin capture's window starts at the
// request on the open tunnel, not before the dial, and ends at its last body
// byte; a reply that is not HTTP keeps its window on the error record; a
// failed dial sent nothing, so its record has none.
func TestProxyAdminWindowAtRequest(t *testing.T) {
	// Replicas run concurrently, so each gets its own run and clock.
	for _, pod := range []string{"a", "garbled", "bad"} {
		rs := []pb.Replica{proxyReplica(pod, corev1.PodRunning, true)}
		c := &phaseClock{t: w0}
		d := &phasedDialer{c: c, d: &fakeAdmin{reply: func(pod, target string) adminReply {
			switch pod {
			case "garbled":
				return adminReply{raw: "not http\r\n\r\n"}
			case "bad":
				return adminReply{dialErr: errors.New("dial failed")}
			}
			return adminBodies(pod, target)
		}}}
		m := clockedRun(t, c, pb.Env{Kube: podsOf(rs...), Replicas: rs}, collect.ProxyAdmin(d, false))
		for f := range adminFiles {
			p := "proxies/gw/" + pod + "/" + f
			w := manifestItem(t, m, p).Observed
			if pod == "bad" {
				if w != (kgwbundle.Observed{}) {
					t.Errorf("%s window %+v, want none", p, w)
				}
				continue
			}
			// Phase 1 is the open tunnel's request, phase 2 the reply of the same tunnel.
			if w.Start.Sub(w0)%(10*time.Second) != time.Second || w.End.Sub(w.Start) != time.Second {
				t.Errorf("%s window %+v, want from a request to its reply", p, w)
			}
		}
	}
}

// phasedServer is an API server whose handler moves the clock to phase 2 of
// each request before it answers with reply, and a client config through the
// guard, the Observe transport and pt.
func phasedServer(t *testing.T, c *phaseClock, pt *phasedTransport, reply http.HandlerFunc) *rest.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := ib.Observe(ib.Guard(&rest.Config{Host: srv.URL}))
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { pt.next = rt; return pt })
	return cfg
}

// requestWindow is request i's window, from its send to its body.
func requestWindow(i int) kgwbundle.Observed {
	return kgwbundle.Observed{Start: stamp(i, 1), End: stamp(i, 2)}
}

// TestStreamWindowsAtTransport: a metrics scrape and a log stream run from
// the request sent to the last byte the Sink read, not from before the
// request; a failed scrape keeps its window on its error record.
func TestStreamWindowsAtTransport(t *testing.T) {
	reply := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "failing") && strings.HasSuffix(r.URL.Path, "/proxy/metrics"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":500}`)
		case strings.HasSuffix(r.URL.Path, "/proxy/metrics"):
			_, _ = io.WriteString(w, "# TYPE up gauge\nup 1\n")
		case strings.HasSuffix(r.URL.Path, "/log"):
			_, _ = io.WriteString(w, "2026-12-10T09:00:00Z started\n")
		default:
			http.NotFound(w, r)
		}
	}
	// Replicas run concurrently, so each run has one.
	for _, tc := range []struct {
		pod, path string
		collector func(cfg *rest.Config) pb.Collector
	}{
		{"a", "proxies/gw/a/metrics.txt", func(cfg *rest.Config) pb.Collector {
			sc, err := collect.StatusScraper(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return collect.ProxyMetrics(sc)
		}},
		{"failing", "proxies/gw/failing/metrics.txt", func(cfg *rest.Config) pb.Collector {
			sc, err := collect.StatusScraper(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return collect.ProxyMetrics(sc)
		}},
		{"a", "proxies/gw/a/logs/kgateway-proxy.log", func(cfg *rest.Config) pb.Collector {
			kube, err := kubernetes.NewForConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			return collect.Logs(collect.KubeLogSource(kube))
		}},
	} {
		c := &phaseClock{t: w0}
		pt := &phasedTransport{c: c}
		cfg := phasedServer(t, c, pt, reply)
		rs := []pb.Replica{proxyReplica(tc.pod, corev1.PodRunning, true)}
		m := clockedRun(t, c, pb.Env{Kube: podsOf(rs...), Replicas: rs, RequestTimeout: 5 * time.Second}, tc.collector(cfg))
		if got, want := manifestItem(t, m, tc.path).Observed, requestWindow(pt.last()); got != want {
			t.Errorf("%s window %+v, want %+v", tc.path, got, want)
		}
	}
}

// TestServedWindowAtTransport: served.json's window runs from the first
// discovery request sent to the last body byte of the last one.
func TestServedWindowAtTransport(t *testing.T) {
	c := &phaseClock{t: w0}
	pt := &phasedTransport{c: c}
	docs := map[string]string{
		"/api":    `{"kind":"APIVersions","versions":["v1"]}`,
		"/apis":   `{"kind":"APIGroupList","groups":[]}`,
		"/api/v1": `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","kind":"Pod","namespaced":true,"verbs":["list"]}]}`,
	}
	cfg := phasedServer(t, c, pt, func(w http.ResponseWriter, r *http.Request) {
		doc, ok := docs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, doc)
	})
	env := pb.Env{Discovery: widgetDiscovery(), Dynamic: crdClient(), RequestTimeout: 5 * time.Second}
	m := clockedRun(t, c, env, collect.APIFrom(cfg))
	want := kgwbundle.Observed{Start: stamp(0, 1), End: stamp(pt.last(), 2)}
	if got := manifestItem(t, m, "cluster/"+pb.ServedFile).Observed; got != want {
		t.Errorf("served.json window %+v, want %+v (requests %v)", got, want, pt.paths)
	}
}

// TestServerInfoWindowAtRequest: server_info.json runs from the request on the
// open tunnel to its last byte read, not from before the dial or to the close;
// a failed capture keeps its window on its error record.
func TestServerInfoWindowAtRequest(t *testing.T) {
	disc, replicas, kube := versionFixture(t, 0)
	for pod, raw := range map[string]string{
		"good-a": okResponse(`{"version":"abc/1.38.4/Clean/RELEASE/BoringSSL","state":"LIVE"}`),
		"good-b": "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n",
	} {
		c := &phaseClock{t: w0}
		d := &phasedDialer{c: c, d: &fakeAdmin{reply: func(string, string) adminReply { return adminReply{raw: raw} }}}
		var rs []pb.Replica
		for _, r := range replicas {
			if r.Pod == pod {
				rs = append(rs, r)
			}
		}
		m := clockedRun(t, c, pb.Env{Kube: kube, Discovery: disc, Replicas: rs}, collect.Version(view.BuildInfo{Version: "test"}, nil, d))
		p := "proxies/gw/" + pod + "/" + pb.ServerInfoFile
		if got := manifestItem(t, m, p).Observed; got != requestWindow(0) {
			t.Errorf("%s window %+v, want %+v", p, got, requestWindow(0))
		}
	}
}

// TestUnsentGetHasNoWindow: a GET whose connection is refused never reached
// the wire, so its error record has no window.
func TestUnsentGetHasNoWindow(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	host := srv.URL
	srv.Close() // nothing listens: the dial is refused before the request is written
	d, err := dynamic.NewForConfig(ib.Observe(ib.Guard(&rest.Config{Host: host})))
	if err != nil {
		t.Fatal(err)
	}
	env := pb.Env{Dynamic: d, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second,
		Scope: pb.Scope{Installs: []pb.Install{{Namespace: "kgateway-system", Deployment: "kgateway"}}}}
	m := clockedRun(t, &phaseClock{t: w0}, env, collect.Install())
	it := manifestItem(t, m, "install/kgateway-system/kgateway.yaml")
	if it.Status == pb.ItemOK || it.Observed != (kgwbundle.Observed{}) {
		t.Errorf("item %+v, want an error record without a window", it)
	}
}

// TestRetriedWindowsAtTransport: API Priority and Fairness answers the first
// attempt of a GET and of a LIST page with 429 and Retry-After, and client-go
// retries. Each window is the answered attempt's, not the rejected one's.
func TestRetriedWindowsAtTransport(t *testing.T) {
	c := &phaseClock{t: w0}
	pt := &phasedTransport{c: c}
	var (
		mu   sync.Mutex
		hits = map[string]int{}
	)
	cfg := phasedServer(t, c, pt, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		first := hits[r.URL.Path] == 1
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if first {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"TooManyRequests","code":429}`)
			return
		}
		switch r.URL.Path {
		case deploymentPath:
			_, _ = io.WriteString(w, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"kgateway","namespace":"kgateway-system","uid":"d1"}}`)
		case classesPath:
			_, _ = io.WriteString(w, `{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClassList","metadata":{},`+
				`"items":[{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClass","metadata":{"name":"gc","uid":"g1"}}]}`)
		default:
			http.NotFound(w, r)
		}
	})
	d, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env := pb.Env{Dynamic: d, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second,
		Scope: pb.Scope{Installs: []pb.Install{{Namespace: "kgateway-system", Deployment: "kgateway"}}}}
	m := clockedRun(t, c, env, collect.Install())
	// The answered attempt is the second request to each path.
	answered := func(path string) int {
		pt.mu.Lock()
		defer pt.mu.Unlock()
		n := 0
		for i, q := range pt.paths {
			if q == path {
				if n++; n == 2 {
					return i
				}
			}
		}
		t.Fatalf("no retry of %s in %v", path, pt.paths)
		return -1
	}
	if got, want := manifestItem(t, m, "install/kgateway-system/kgateway.yaml").Observed, requestWindow(answered(deploymentPath)); got != want {
		t.Errorf("Deployment window %+v, want %+v", got, want)
	}
	for _, o := range m.Lists {
		if want := requestWindow(answered(classesPath)); o.Resource == "gatewayclasses" && o.Observed != want {
			t.Errorf("gatewayclasses window %+v, want %+v", o.Observed, want)
		}
	}
}

// flushFails is a transport whose write reaches only its buffer: it reports
// the request written, then fails before any response headers.
type flushFails struct{}

func (flushFails) RoundTrip(req *http.Request) (*http.Response, error) {
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.WroteRequest != nil {
		trace.WroteRequest(httptrace.WroteRequestInfo{})
	}
	return nil, errors.New("write: broken pipe")
}

// TestUnansweredGetHasNoWindow: a GET whose buffered write fails before any
// response headers arrive has an error record without a window.
func TestUnansweredGetHasNoWindow(t *testing.T) {
	d, err := dynamic.NewForConfig(ib.Observe(ib.Guard(&rest.Config{Host: "http://api.invalid", Transport: flushFails{}})))
	if err != nil {
		t.Fatal(err)
	}
	env := pb.Env{Dynamic: d, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second,
		Scope: pb.Scope{Installs: []pb.Install{{Namespace: "kgateway-system", Deployment: "kgateway"}}}}
	m := clockedRun(t, &phaseClock{t: w0}, env, collect.Install())
	it := manifestItem(t, m, "install/kgateway-system/kgateway.yaml")
	if it.Status == pb.ItemOK || it.Observed != (kgwbundle.Observed{}) {
		t.Errorf("item %+v, want an error record without a window", it)
	}
}

// respOnly is a transport that reports response headers but no request
// write, then answers path's body.
type respOnly map[string]string

func (r respOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.GotFirstResponseByte != nil {
		trace.GotFirstResponseByte()
	}
	body, ok := r[req.URL.Path]
	status := http.StatusOK
	if !ok {
		status, body = http.StatusNotFound, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":404}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

// TestGetWithoutWriteHasNoWindow: a GET that succeeds although the transport
// reported no request write has no window, and kgwbundle reads it as unknown.
func TestGetWithoutWriteHasNoWindow(t *testing.T) {
	tr := respOnly{deploymentPath: `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"kgateway","namespace":"kgateway-system","uid":"d1"}}`}
	d, err := dynamic.NewForConfig(ib.Observe(ib.Guard(&rest.Config{Host: "http://api.invalid", Transport: tr})))
	if err != nil {
		t.Fatal(err)
	}
	env := pb.Env{Dynamic: d, Discovery: widgetDiscovery(), RequestTimeout: 5 * time.Second,
		Scope: pb.Scope{Installs: []pb.Install{{Namespace: "kgateway-system", Deployment: "kgateway"}}}}
	b := runRead(t, env, collect.Install())
	const p = "install/kgateway-system/kgateway.yaml"
	if rs := b.Records(p); len(rs) != 1 || rs[0].Status != kgwbundle.ItemOK {
		t.Fatalf("records %+v, want one ok record", rs)
	}
	if w, ok := b.ReadWindow(p); ok {
		t.Errorf("window %+v, want unknown", w)
	}
}

// lateWrite is a transport that reports response headers and returns, then
// reports the request write during the body's first read, as HTTP/2 can
// when its read loop beats the writer; with noWrite it never reports one.
type lateWrite struct{ noWrite bool }

func (l lateWrite) RoundTrip(req *http.Request) (*http.Response, error) {
	trace := httptrace.ContextClientTrace(req.Context())
	if trace != nil && trace.GotFirstResponseByte != nil {
		trace.GotFirstResponseByte()
	}
	body := "2026-12-10T09:00:00Z started\n"
	if strings.HasSuffix(req.URL.Path, "/proxy/metrics") {
		body = "# TYPE up gauge\nup 1\n"
	}
	var write func()
	if !l.noWrite && trace != nil && trace.WroteRequest != nil {
		write = func() { trace.WroteRequest(httptrace.WroteRequestInfo{}) }
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: &firstRead{ReadCloser: io.NopCloser(strings.NewReader(body)), first: write},
		Request: req}, nil
}

// firstRead calls first, if set, before its first read.
type firstRead struct {
	io.ReadCloser
	once  sync.Once
	first func()
}

func (f *firstRead) Read(p []byte) (int, error) {
	f.once.Do(func() {
		if f.first != nil {
			f.first()
		}
	})
	return f.ReadCloser.Read(p)
}

// TestStreamWindowAtCommit: a metrics scrape and a log stream whose request
// write is reported only while the body is read have a window once
// committed; without any reported write they have none.
func TestStreamWindowAtCommit(t *testing.T) {
	for _, noWrite := range []bool{false, true} {
		cfg := ib.Observe(ib.Guard(&rest.Config{Host: "http://api.invalid", Transport: lateWrite{noWrite: noWrite}}))
		sc, err := collect.StatusScraper(cfg)
		if err != nil {
			t.Fatal(err)
		}
		kube, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		rs := []pb.Replica{proxyReplica("a", corev1.PodRunning, true)}
		b := runReadReplicas(t, pb.Env{Kube: podsOf(rs...), Replicas: rs, RequestTimeout: 5 * time.Second},
			collect.ProxyMetrics(sc), collect.Logs(collect.KubeLogSource(kube)))
		for _, p := range []string{"proxies/gw/a/metrics.txt", "proxies/gw/a/logs/kgateway-proxy.log"} {
			if rs := b.Records(p); len(rs) != 1 || rs[0].Status != kgwbundle.ItemOK {
				t.Fatalf("%s records %+v, want one ok record", p, rs)
			}
			if _, ok := b.ReadWindow(p); ok == noWrite {
				t.Errorf("no write %v: %s window known %v", noWrite, p, ok)
			}
		}
	}
}

// runReadReplicas is runRead with env's replicas inventoried in the
// manifest, so a replica's items can be evidence.
func runReadReplicas(t *testing.T, env pb.Env, cs ...pb.Collector) *kgwbundle.Bundle {
	t.Helper()
	l, err := ib.DefaultLimits(ib.MinSize)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ib.NewSpool(t.TempDir(), l.RAM, l.MaxSize)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := ib.NewWriter(ib.Stdout(&buf), sp, "kgwctl-bundle-test", l, redact.Options{}, "", time.Now)
	if _, err := ib.Run(context.Background(), cs, env, w, ib.Manifest{Replicas: env.Replicas}, ib.RunOptions{Workers: 1}); err != nil {
		t.Fatal(err)
	}
	b, err := kgwbundle.Read(bytes.NewReader(buf.Bytes()), kgwbundle.ReadOptions{MaxTotal: l.MaxSize})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
