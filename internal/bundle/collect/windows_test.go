package collect_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/collect"
	"github.com/DuncanDoyle/kgwctl/internal/proxydump"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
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

// stamp is request i's time at phase k: 1 sent, 2 body served, 3 body closed.
func stamp(i, k int) time.Time { return w0.Add(time.Duration(i*10+k) * time.Second) }

// phasedTransport moves the clock to phase 1 as request i is sent and to
// phase 3 when client-go closes its body, after decoding it.
type phasedTransport struct {
	next  http.RoundTripper
	c     *phaseClock
	mu    sync.Mutex
	paths []string
}

func (p *phasedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	p.mu.Lock()
	i := len(p.paths)
	p.paths = append(p.paths, req.URL.Path)
	p.mu.Unlock()
	p.c.set(stamp(i, 1))
	resp, err := p.next.RoundTrip(req)
	if err == nil {
		resp.Body = &closeHook{ReadCloser: resp.Body, close: func() { p.c.set(stamp(i, 3)) }}
	}
	return resp, err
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
	close func()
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
		c.set(stamp(pt.index(t, r.URL.Path), 2))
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
	return &phasedConn{ReadWriteCloser: conn, reply: func() { p.c.set(stamp(i, 2)) }}, stop, nil
}

type phasedConn struct {
	io.ReadWriteCloser
	once  sync.Once
	reply func()
}

func (c *phasedConn) Read(p []byte) (int, error) {
	c.once.Do(c.reply)
	return c.ReadWriteCloser.Read(p)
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
