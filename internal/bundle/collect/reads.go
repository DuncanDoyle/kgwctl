package collect

import (
	"context"
	"strings"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
	ib "github.com/DuncanDoyle/kgwctl/internal/bundle"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// windowed returns a Sink whose writes carry the read window from start to
// end, or to the last body byte when end is zero; s itself without the seam.
func windowed(s pb.Sink, start, end time.Time) pb.Sink {
	if r, ok := s.(ib.Reads); ok && !start.IsZero() {
		return r.Window(ib.ReadWindow{Start: start, End: end})
	}
	return s
}

// getRead is one GET through the writer's seam.
type getRead struct {
	s pb.Sink
	q *ib.Request
}

// beginGet starts a GET whose window the Observe transport records, from the
// request sent to its last body byte. Send it with the returned context.
func beginGet(ctx context.Context, s pb.Sink) (context.Context, getRead) {
	r, _ := s.(ib.Reads)
	ctx, q := ib.NewRequest(ctx, r)
	return ctx, getRead{s: s, q: q}
}

// sink returns the Sink for the GET's records, its error included, which
// carry its window; s itself without the seam. Call it once the GET returned.
func (g getRead) sink() pb.Sink {
	w := g.q.Window()
	return windowed(g.s, w.Start, w.End)
}

// errSink returns the Sink for the GET's error record: with its window only
// when response headers arrived, so a request that may never have left a
// buffer has none.
func (g getRead) errSink() pb.Sink {
	if !g.q.Answered() {
		return g.s
	}
	return g.sink()
}

// streamSink returns the Sink for a streamed body: its window starts when the
// request was sent and ends at the last byte the Sink reads.
func (g getRead) streamSink() pb.Sink {
	if r, ok := g.s.(ib.Reads); ok && g.q != nil {
		return r.Window(ib.ReadWindow{From: g.q})
	}
	return g.s
}

// listing is one LIST through the writer's seam; run is nil without it.
type listing struct {
	s   pb.Sink
	run *ib.ListRun
}

// beginList registers spec's list outcome before its first request.
func beginList(s pb.Sink, spec ib.ListSpec) listing {
	l := listing{s: s}
	if r, ok := s.(ib.Reads); ok {
		l.run = r.List(spec)
	}
	return l
}

// sink returns the Sink for writes that name the list, each holding objects
// listed objects; s itself without the seam.
func (l listing) sink(objects int) pb.Sink {
	if l.run == nil {
		return l.s
	}
	return l.run.Sink(objects)
}

// builtIn reports whether group is a built-in API group: a CRD group always
// holds a dot, and the dotted built-in groups the collectors list are named.
func builtIn(group string) bool {
	return !strings.Contains(group, ".") || group == "discovery.k8s.io" || group == "apiextensions.k8s.io"
}

// keepFilter is the keep filter when env has one.
func keepFilter(env pb.Env) []kgwbundle.ListFilter {
	if env.Keep == nil {
		return nil
	}
	return []kgwbundle.ListFilter{kgwbundle.FilterKeep}
}

// exclusions counts left-out objects per namespace and reason.
type exclusions map[kgwbundle.ListExclusion]int

func (e exclusions) add(ns, reason string) {
	e[kgwbundle.ListExclusion{Namespace: ns, Reason: reason}]++
}

func (e exclusions) list() []kgwbundle.ListExclusion {
	out := make([]kgwbundle.ListExclusion, 0, len(e))
	for k, n := range e {
		k.Count = n
		out = append(out, k)
	}
	return out
}

// listSpec is the list of k in ns; "" lists all namespaces, or the cluster
// for a cluster-scoped kind.
func listSpec(k kind, ns string, filters []kgwbundle.ListFilter) ib.ListSpec {
	return ib.ListSpec{GVR: k.gvr, Kind: k.kind, Namespace: ns, Cluster: !k.namespaced, BuiltIn: builtIn(k.gvr.Group), Filters: filters}
}
