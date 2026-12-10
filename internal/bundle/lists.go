package bundle

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/DuncanDoyle/kgwbundle"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// Reads is the writer's internal seam for list outcomes and read windows
// (phase 4c design §14.3, §14.4). Every Sink from Writer.Sink implements it;
// built-in collectors reach it by type assertion. List and Window take types
// only this module can name, so a downstream collector's items carry
// neither a list nor a window.
type Reads interface {
	// List registers a list outcome for spec, not-attempted until its first
	// page is sent. It returns nil once sealed or for a spec with an invalid
	// name; a nil ListRun records nothing.
	List(spec ListSpec) *ListRun
	// Now reads the writer's clock, the clock of every read window.
	Now() time.Time
	// Window returns a Sink whose writes carry the read window r.
	Window(r ReadWindow) pb.Sink
}

// ReadWindow is a read window on the writer's clock. Start is when the
// request was sent; End when the last body byte was read, or zero for a
// stream the Sink reads, whose window ends at the last byte it reads.
type ReadWindow struct {
	Start, End time.Time
	// From, if set, gives the start when the item is committed, after its
	// body was read: From's Start then. The window ends at the last body byte.
	From *Request
}

// ListSpec is one built-in LIST: the request, its domain and shape, and the
// filters the collector applies.
type ListSpec struct {
	GVR schema.GroupVersionResource
	// Kind is the kind discovery gave for GVR.
	Kind string
	// Namespace is the one namespace listed. Empty lists all namespaces, or a
	// cluster-scoped kind when Cluster is set.
	Namespace string
	Cluster   bool
	// Projection marks the Namespace files and crds.json.
	Projection bool
	// BuiltIn marks a built-in kind, whose list envelope kind is <Kind>List.
	BuiltIn bool
	Filters []kgwbundle.ListFilter
}

// listPhase is where a list stands.
type listPhase int

const (
	listRegistered listPhase = iota // no page sent
	listSending                     // a page in flight, or between pages
	listDone                        // last page accounted, members fixed
	listFailed                      // an error or a page that failed the checks
)

// listState is one list outcome; the writer's mutex guards it, and seal
// freezes it.
type listState struct {
	spec      ListSpec
	collector string
	seq       int
	id        string // numbered at commit

	phase      listPhase
	status     kgwbundle.ListStatus // denied or failed, when listFailed
	reason     kgwbundle.ListReason
	pages      int
	listed     int
	body       bool          // a 2xx body delivered a byte
	cur        *pageRecorder // the page in flight
	listKind   string
	start, end time.Time
	// noWindow marks a list with an accounted page that had no window.
	noWindow bool
	members  int
	excluded []kgwbundle.ListExclusion

	ended   int  // member writes recorded
	late    bool // seal came before every member write was recorded
	placed  int  // members placed at commit
	written int  // objects in placed members
}

// ListRun is one registered list. Its methods are safe to call concurrently
// with Seal: once sealed they change nothing.
type ListRun struct {
	s  *sink
	st *listState
}

// Page is one page request of a ListRun.
type Page struct {
	rec        *pageRecorder
	n          int
	listKind   string
	start, end time.Time
}

// nameRe bounds a version or resource name taken from discovery.
var nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// List implements Reads.
func (s *sink) List(spec ListSpec) *ListRun {
	group := pb.Core
	if spec.GVR.Group != "" {
		group = spec.GVR.Group
	}
	_, gerr := pb.Name(pb.Group, group)
	_, kerr := pb.Name(pb.Kind, spec.Kind)
	if gerr != nil || kerr != nil || !nameRe.MatchString(spec.GVR.Version) || !nameRe.MatchString(spec.GVR.Resource) {
		return nil
	}
	if spec.Namespace != "" {
		if _, err := pb.Name(pb.Namespace, spec.Namespace); err != nil || spec.Cluster {
			return nil
		}
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.sealed {
		return nil
	}
	s.w.seq++
	st := &listState{spec: spec, collector: s.name, seq: s.w.seq}
	st.spec.Filters = slices.Clone(spec.Filters)
	s.w.lists = append(s.w.lists, st)
	return &ListRun{s: s, st: st}
}

// Now implements Reads.
func (s *sink) Now() time.Time { return s.w.now() }

// Window implements Reads.
func (s *sink) Window(r ReadWindow) pb.Sink {
	return &sink{w: s.w, name: s.name, read: read{start: r.Start, end: r.End, from: r.From}}
}

// Sink returns a Sink whose writes name the list, each holding objects
// listed objects. An error record it writes names the list too.
func (r *ListRun) Sink(objects int) pb.Sink {
	return &sink{w: r.s.w, name: r.s.name, read: read{list: r.st, objects: objects}}
}

// Send starts a page request. The request must be sent with the returned
// context, whose recorder the Observe transport fills: the page's window
// runs from the request sent to its last body byte, and the first page's
// start is the list's.
func (r *ListRun) Send(ctx context.Context) (context.Context, *Page) {
	if r == nil {
		return ctx, &Page{rec: &pageRecorder{}}
	}
	w := r.s.w
	rec := &pageRecorder{now: w.now, page: true}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.sealed && (r.st.phase == listRegistered || r.st.phase == listSending) {
		r.st.phase, r.st.cur = listSending, rec
	}
	return context.WithValue(ctx, recorderKey{}, rec), &Page{rec: rec}
}

// errUndecodable fails a page that fails the checks of §14.3.
var errUndecodable = errors.New("list page undecodable")

// Check takes the answer to page p. It checks a page against the request
// before client-go's decoding is trusted, and returns nil for a good page.
// Otherwise it records the list as denied or failed and returns the error,
// for the collector's error record.
func (r *ListRun) Check(p *Page, l *unstructured.UnstructuredList, err error) error {
	if r == nil {
		return err
	}
	// A whole 2xx body that client-go could not decode is undecodable too.
	undecodable := err != nil && p.rec.wholeBody()
	if err == nil {
		n, kind, cerr := checkPage(p.rec, l, r.st.spec)
		p.rec.release()
		if cerr == nil {
			p.n, p.listKind = n, kind
			p.start, p.end, _ = p.rec.window()
			return nil
		}
		err, undecodable = fmt.Errorf("%w: %s", errUndecodable, cerr), true
	}
	w := r.s.w
	w.mu.Lock()
	defer w.mu.Unlock()
	st := r.st
	if w.sealed || st.phase != listSending {
		return err
	}
	st.phase, st.cur, st.status = listFailed, nil, kgwbundle.ListFailed
	if apierrors.IsForbidden(err) {
		st.status = kgwbundle.ListDenied
	}
	st.body = st.body || p.rec.bodyByte() || undecodable
	switch {
	case undecodable:
		st.reason = kgwbundle.ListReasonUndecodable
	case st.pages > 0:
		st.reason = kgwbundle.ListReasonErrorAfterPage
	case !st.body:
		st.reason = kgwbundle.ListReasonNoBody
	}
	return err
}

// Page accounts p, a checked page with a continuation.
func (r *ListRun) Page(p *Page) { r.account(p, false, 0, nil) }

// Done accounts p, the last checked page, and fixes the members due for the
// list and the objects its filters left out, before any member is written.
func (r *ListRun) Done(p *Page, members int, excluded []kgwbundle.ListExclusion) {
	r.account(p, true, members, excluded)
}

func (r *ListRun) account(p *Page, last bool, members int, excluded []kgwbundle.ListExclusion) {
	if r == nil {
		return
	}
	w := r.s.w
	w.mu.Lock()
	defer w.mu.Unlock()
	st := r.st
	if w.sealed || st.phase != listSending {
		return
	}
	if st.pages == 0 {
		st.start = p.start
	}
	st.noWindow = st.noWindow || p.start.IsZero()
	st.pages++
	st.listed += p.n
	st.body = true
	st.listKind, st.end, st.cur = p.listKind, p.end, nil
	if last {
		st.phase, st.members = listDone, members
		st.excluded = slices.Clone(excluded)
		slices.SortFunc(st.excluded, func(a, b kgwbundle.ListExclusion) int {
			return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Reason, b.Reason))
		})
	}
}

// sealLists freezes every outcome at seal; the caller holds w.mu.
func (w *Writer) sealLists() {
	for _, st := range w.lists {
		if st.phase == listSending && st.cur != nil {
			st.body = st.body || st.cur.bodyByte()
		}
		if st.phase == listDone && st.ended < st.members {
			st.late = true
		}
	}
}

// settleLists counts each list's placed members and written objects,
// numbers the outcomes in collector order and names each record's list; the
// caller holds w.mu, after place.
func (w *Writer) settleLists() []kgwbundle.ListOutcome {
	rank := func(c string) int {
		if i := slices.Index(w.order, c); i >= 0 {
			return i
		}
		return len(w.order)
	}
	slices.SortStableFunc(w.lists, func(a, b *listState) int {
		return cmp.Or(cmp.Compare(rank(a.collector), rank(b.collector)), cmp.Compare(a.collector, b.collector), cmp.Compare(a.seq, b.seq))
	})
	for i, st := range w.lists {
		st.id, st.placed, st.written = fmt.Sprintf("l%d", i+1), 0, 0
	}
	for _, r := range w.records {
		if r.list == nil {
			continue
		}
		r.item.List = r.list.id
		if r.e != nil {
			r.list.placed++
			r.list.written += r.objects
		}
	}
	out := make([]kgwbundle.ListOutcome, len(w.lists))
	for i, st := range w.lists {
		out[i] = st.outcome()
	}
	return out
}

// outcome renders st under the writer status rules of §14.3.
func (st *listState) outcome() kgwbundle.ListOutcome {
	sp := st.spec
	o := kgwbundle.ListOutcome{ID: st.id, Group: sp.GVR.Group, Version: sp.GVR.Version, Resource: sp.GVR.Resource, Kind: sp.Kind,
		Domain: kgwbundle.DomainAllNamespaces, Shape: kgwbundle.ShapeObject, Filters: sp.Filters, ListKind: st.listKind}
	switch {
	case sp.Cluster:
		o.Domain = kgwbundle.DomainCluster
	case sp.Namespace != "":
		o.Domain, o.Namespace = kgwbundle.DomainNamespace, sp.Namespace
	}
	if sp.Projection {
		o.Shape = kgwbundle.ShapeProjection
	}
	if st.phase == listRegistered {
		o.Status = kgwbundle.ListNotAttempted
		return o
	}
	pages, listed, body := st.pages, st.listed, st.body
	o.Pages, o.Listed, o.BodyReceived = &pages, &listed, &body
	// A page without a window leaves the list's window unknown.
	if st.pages > 0 && !st.noWindow {
		o.Observed = kgwbundle.Observed{Start: st.start.UTC(), End: st.end.UTC()}
	}
	switch st.phase {
	case listSending:
		o.Status, o.Reason = kgwbundle.ListFailed, kgwbundle.ListReasonInFlight
		return o
	case listFailed:
		o.Status, o.Reason = st.status, st.reason
		return o
	}
	members, written := st.members, st.written
	o.Members, o.Written, o.Excluded = &members, &written, st.excluded
	excl, since := 0, slices.Contains(sp.Filters, kgwbundle.FilterSince)
	for _, e := range st.excluded {
		excl += e.Count
	}
	switch {
	case st.placed < st.members:
		o.Status, o.Reason = kgwbundle.ListIncomplete, kgwbundle.ListReasonDropped
		if st.late {
			o.Reason = kgwbundle.ListReasonLate
		}
	case written+excl < listed:
		o.Status, o.Reason = kgwbundle.ListIncomplete, kgwbundle.ListReasonDropped
	case excl == 0 && !since:
		o.Status = kgwbundle.ListComplete
	default:
		o.Status = kgwbundle.ListFiltered
	}
	return o
}

// read is what a Sink's writes record: the list they belong to, or a read
// window.
type read struct {
	list    *listState
	objects int // listed objects in each write
	start   time.Time
	end     time.Time // zero: the last body byte read
	from    *Request  // set: the start is from's Start at commit
}

// observed is c's read window, ending at the last body byte read when the
// read set no end; zero when c has no valid window.
func (c *call) observed() kgwbundle.Observed {
	r := c.read
	if r.from != nil {
		// Read at commit: HTTP/2 can report the request write while the body is read.
		r.start, r.end = r.from.Start(), time.Time{}
	}
	if r.start.IsZero() {
		return kgwbundle.Observed{}
	}
	end := r.end
	if end.IsZero() {
		if t := c.lastRead.Load(); t != nil {
			end = *t
		}
	}
	if end.IsZero() || end.Before(r.start) {
		return kgwbundle.Observed{}
	}
	return kgwbundle.Observed{Start: r.start.UTC(), End: end.UTC()}
}

// timed returns r, noting the time of each read in c when c's window ends
// at its last body byte.
func (w *Writer) timed(c *call, r io.Reader) io.Reader {
	if c.read.from == nil && (c.read.start.IsZero() || !c.read.end.IsZero()) {
		return r
	}
	return &timedReader{r: r, c: c, now: w.now}
}

type timedReader struct {
	r   io.Reader
	c   *call
	now func() time.Time
}

func (t *timedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	// A stalled body that fails keeps its last byte's time; one with no byte ends at its EOF or failure.
	if n > 0 || err != nil && t.c.lastRead.Load() == nil {
		now := t.now()
		t.c.lastRead.Store(&now)
	}
	return n, err
}

// Request is one GET's read window, filled by the Observe transport.
type Request struct {
	rec *pageRecorder
}

// NewRequest starts a GET on r's clock. The request must be sent with the
// returned context. A nil r gives a Request with no window.
func NewRequest(ctx context.Context, r Reads) (context.Context, *Request) {
	if r == nil {
		return ctx, &Request{}
	}
	rec := &pageRecorder{now: r.Now}
	return context.WithValue(ctx, recorderKey{}, rec), &Request{rec: rec}
}

// Window is the GET's read window, from the request written to its last body
// byte, or to its failure. It is zero unless the transport reported both a
// request write and a response; call it once the body is read.
func (q *Request) Window() ReadWindow {
	if q.rec == nil {
		return ReadWindow{}
	}
	start, end, _ := q.rec.window()
	return ReadWindow{Start: start, End: end}
}

// Answered reports whether an attempt reported both a request write and a
// response; only then does an error record keep its window.
func (q *Request) Answered() bool {
	if q.rec == nil {
		return false
	}
	q.rec.mu.Lock()
	defer q.rec.mu.Unlock()
	for _, a := range q.rec.attempts {
		if a.complete() {
			return true
		}
	}
	return false
}

// Start starts the window of a streamed body, which the Sink ends at the last
// byte it reads: the earliest start of the attempts that reported both a
// request write and a response, zero when none did.
func (q *Request) Start() time.Time {
	if q.rec == nil {
		return time.Time{}
	}
	q.rec.mu.Lock()
	defer q.rec.mu.Unlock()
	var t time.Time
	for _, a := range q.rec.attempts {
		if a.complete() && (t.IsZero() || a.start().Before(t)) {
			t = a.start()
		}
	}
	return t
}

// Transport returns next with q's recorder in each request's context, for a
// client that takes no context, such as discovery. next must hold the Observe
// transport, and the requests through it share one window.
func (q *Request) Transport(next http.RoundTripper) http.RoundTripper {
	if q.rec == nil {
		return next
	}
	return requestTransport{next: next, rec: q.rec}
}

type requestTransport struct {
	next http.RoundTripper
	rec  *pageRecorder
}

func (t requestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.next.RoundTrip(req.WithContext(context.WithValue(req.Context(), recorderKey{}, t.rec)))
}

// recorderKey carries a request's recorder in its context.
type recorderKey struct{}

// pageRecorder is what the Observe transport saw of one request: when it was
// sent and when its last body byte was read, on the writer's clock, and for
// a list page its 2xx body.
type pageRecorder struct {
	mu   sync.Mutex
	now  func() time.Time // nil records no times
	page bool             // keep a 2xx body for the page checks
	// attempts holds each request's latest attempt, by method and URL: a
	// retry replaces the attempt the server turned away.
	attempts map[string]*attempt
	seen     bool // a 2xx response reached the transport
	body     bool // a 2xx body delivered a byte
	eof      bool // the 2xx body was read to its end
	raw      bytes.Buffer
}

// attempt is one attempt of a request, on one connection: when the request
// was last written, when its response headers arrived and when its last body
// byte, or its failure, was read. The write and response callbacks can come
// in either order, as HTTP/2's read loop races the writer.
type attempt struct {
	wrote, resp, last time.Time
}

// complete reports whether a reported both a request write and a response;
// only then does it have a window.
func (a *attempt) complete() bool { return !a.wrote.IsZero() && !a.resp.IsZero() }

// start is a's window start: its last write, never later than its response.
func (a *attempt) start() time.Time {
	if a.resp.Before(a.wrote) {
		return a.resp
	}
	return a.wrote
}

// begin starts an attempt of req, replacing an earlier attempt of the same
// request, which client-go retries only after the server turned it away.
func (r *pageRecorder) begin(req *http.Request) *attempt {
	a := &attempt{}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.attempts == nil {
		r.attempts = map[string]*attempt{}
	}
	r.attempts[req.Method+" "+req.URL.String()] = a
	return a
}

// newConn starts a over on a new connection, as Go's transport does when it
// retries there after an HTTP/2 GOAWAY or replays an HTTP/1.1 request.
func (r *pageRecorder) newConn(a *attempt) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*a = attempt{}
}

// markWrote notes a request write of a; the last one counts.
func (r *pageRecorder) markWrote(a *attempt) {
	if r.now == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a.wrote = r.now()
}

// markResp notes that a's response headers arrived.
func (r *pageRecorder) markResp(a *attempt) {
	if r.now == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a.resp = r.now()
}

// markRead notes a body read of a: a byte, or a failure or EOF before any
// byte. The caller holds r.mu.
func (r *pageRecorder) markRead(a *attempt, n int, err error) {
	if r.now == nil || n == 0 && (err == nil || !a.last.IsZero()) {
		return
	}
	a.last = r.now()
}

// window is the read window of the latest attempts that reported both a
// request write and a response: from the earliest start to the last read.
// ok is false, and the window zero, when none did or none was read.
func (r *pageRecorder) window() (start, end time.Time, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.attempts {
		if !a.complete() {
			continue
		}
		if !ok || a.start().Before(start) {
			start = a.start()
		}
		if !ok || a.last.After(end) {
			end = a.last
		}
		ok = true
	}
	if !ok || end.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

func (r *pageRecorder) bodyByte() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body
}

// release drops the raw page once it is checked.
func (r *pageRecorder) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.raw = bytes.Buffer{}
}

func (r *pageRecorder) wholeBody() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen && r.eof
}

// Observe returns a copy of cfg whose transport records, for a request sent
// with a ListRun page's or a Request's context, when it was sent and when its
// last body byte was read (§14.4). For a page it also records whether a 2xx
// response delivered a body byte and the body itself, so the writer tells no
// response from a bad one and checks the raw page (§14.3). Other requests pass
// unchanged.
func Observe(cfg *rest.Config) *rest.Config {
	c := rest.CopyConfig(cfg)
	c.Wrap(func(rt http.RoundTripper) http.RoundTripper { return &observer{next: rt} })
	return c
}

type observer struct{ next http.RoundTripper }

// WrappedRoundTripper lets client-go find the inner transport.
func (o *observer) WrappedRoundTripper() http.RoundTripper { return o.next }

func (o *observer) RoundTrip(req *http.Request) (*http.Response, error) {
	rec, _ := req.Context().Value(recorderKey{}).(*pageRecorder)
	if rec == nil {
		return o.next.RoundTrip(req)
	}
	// A window needs both a request write and a response on one connection.
	a := rec.begin(req)
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { rec.newConn(a) },
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				rec.markWrote(a)
			}
		},
		GotFirstResponseByte: func() { rec.markResp(a) },
	}))
	resp, err := o.next.RoundTrip(req)
	if err != nil {
		rec.mu.Lock()
		rec.markRead(a, 0, err)
		rec.mu.Unlock()
		return resp, err
	}
	data := rec.page && resp.StatusCode >= 200 && resp.StatusCode <= 299
	if data {
		rec.mu.Lock()
		rec.seen = true
		rec.raw.Reset() // a retried request keeps only its last body
		rec.eof = false
		rec.mu.Unlock()
	}
	resp.Body = &recordedBody{ReadCloser: resp.Body, rec: rec, a: a, data: data}
	return resp, nil
}

// recordedBody notes the time of each body read and, for a 2xx page, the body.
type recordedBody struct {
	io.ReadCloser
	rec  *pageRecorder
	a    *attempt
	data bool
}

func (b *recordedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.rec.mu.Lock()
	defer b.rec.mu.Unlock()
	b.rec.markRead(b.a, n, err)
	if !b.data {
		return n, err
	}
	if n > 0 {
		b.rec.body = true
		b.rec.raw.Write(p[:n])
	}
	if err == io.EOF {
		b.rec.eof = true
	}
	return n, err
}

// rawList is the part of a raw list page the checks read.
type rawList struct {
	APIVersion *string          `json:"apiVersion"`
	Kind       *string          `json:"kind"`
	Metadata   *json.RawMessage `json:"metadata"`
	Items      json.RawMessage  `json:"items"`
}

// typeMeta is an item's apiVersion and kind, when present.
type typeMeta struct {
	APIVersion *string `json:"apiVersion"`
	Kind       *string `json:"kind"`
}

// checkPage checks a page against spec, on the raw body when the Observe
// transport saw it, else on client-go's decoding (a client without the
// transport, as in tests). It returns the objects and the envelope kind.
func checkPage(rec *pageRecorder, l *unstructured.UnstructuredList, spec ListSpec) (int, string, error) {
	if l == nil {
		return 0, "", errors.New("no list")
	}
	rec.mu.Lock()
	// client-go has read the whole body, so the transport writes no more.
	seen, raw := rec.seen, rec.raw.Bytes()
	rec.mu.Unlock()
	if !seen {
		items := make([]typeMeta, len(l.Items))
		for i := range l.Items {
			v, k := l.Items[i].GetAPIVersion(), l.Items[i].GetKind()
			items[i] = typeMeta{&v, &k}
		}
		kind := l.GetKind()
		if err := checkEnvelope(l.GetAPIVersion(), kind, items, spec); err != nil {
			return 0, "", err
		}
		return len(l.Items), kind, nil
	}
	var p rawList
	if err := json.Unmarshal(raw, &p); err != nil {
		return 0, "", errors.New("not a JSON object")
	}
	if t := bytes.TrimSpace(p.Items); len(t) == 0 || t[0] != '[' {
		return 0, "", errors.New("items is not an array")
	}
	if p.Metadata != nil {
		var md struct {
			Continue *json.RawMessage `json:"continue"`
		}
		if json.Unmarshal(*p.Metadata, &md) != nil {
			return 0, "", errors.New("metadata is not an object")
		}
		if md.Continue != nil {
			if t := bytes.TrimSpace(*md.Continue); len(t) == 0 || t[0] != '"' {
				return 0, "", errors.New("metadata.continue is not a string")
			}
		}
	}
	var items []typeMeta
	if err := json.Unmarshal(p.Items, &items); err != nil {
		return 0, "", errors.New("an item is not an object")
	}
	if p.APIVersion == nil || p.Kind == nil {
		return 0, "", errors.New("no apiVersion or kind")
	}
	if err := checkEnvelope(*p.APIVersion, *p.Kind, items, spec); err != nil {
		return 0, "", err
	}
	if len(items) != len(l.Items) {
		return 0, "", errors.New("item count differs from the decoded list")
	}
	return len(items), *p.Kind, nil
}

// checkEnvelope checks that a page names what spec asked for: its
// apiVersion, a <Kind>List for a built-in kind or another valid kind for a
// custom resource, and each item's apiVersion and kind when present.
func checkEnvelope(apiVersion, kind string, items []typeMeta, spec ListSpec) error {
	gv := spec.GVR.GroupVersion().String()
	if apiVersion != gv {
		return errors.New("apiVersion differs from the request")
	}
	if _, err := pb.Name(pb.Kind, kind); err != nil || kind == spec.Kind || spec.BuiltIn && kind != spec.Kind+"List" {
		return errors.New("kind is not a list of the requested kind")
	}
	for _, it := range items {
		if it.APIVersion != nil && *it.APIVersion != "" && *it.APIVersion != gv || it.Kind != nil && *it.Kind != "" && *it.Kind != spec.Kind {
			return errors.New("an item is not of the requested kind")
		}
	}
	return nil
}
