package bundle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	yamlv2 "go.yaml.in/yaml/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// sink is a collector's view of the writer: the Sink methods plus the built-in
// JSON writer, so no content type without a redactor can be written.
type sink struct {
	w    *Writer
	name string
	// read is what this Sink's writes record: a list or a read window (Reads).
	read read
}

func (s *sink) Object(ctx context.Context, p pb.Path, u *unstructured.Unstructured, src pb.Source) error {
	c, err := s.w.begin(ctx, s.name, s.read, p, ContentObject, src, false)
	if err != nil {
		return err
	}
	obj := u.DeepCopy()
	fs, err := redact.Object(obj, s.w.ro)
	if errors.Is(err, redact.ErrForbiddenKind) {
		return s.w.finish(c, outcome{status: pb.ItemFailed, reason: ReasonForbiddenKind, err: fmt.Errorf("%w: %s", pb.ErrForbiddenKind, obj.GetKind())})
	}
	if errors.Is(err, redact.ErrMissingKind) {
		return s.w.finish(c, outcome{status: pb.ItemFailed, reason: ReasonMissingKind, err: pb.ErrMissingKind})
	}
	if err != nil {
		return s.w.finish(c, outcome{status: pb.ItemFailed, reason: s.w.errorText(err), err: err})
	}
	body, over, err := encodeYAML(obj.Object, s.w.lim.Other)
	if err != nil {
		return s.w.finish(c, outcome{status: pb.ItemFailed, reason: s.w.errorText(err), err: err})
	}
	if over {
		return s.w.finish(c, outcome{status: pb.ItemDropped, reason: ReasonSizeCap, err: fmt.Errorf("%w: %s", pb.ErrBudget, ReasonSizeCap)})
	}
	// Readers decode objects under the shared limits, so one over them is a gap here too.
	if kgwbundle.CheckYAML(body, kgwbundle.DefaultYAMLLimits) != nil {
		return s.w.finish(c, outcome{status: pb.ItemDropped, reason: ReasonStructureLimit, err: fmt.Errorf("%w: %s", pb.ErrBudget, ReasonStructureLimit)})
	}
	return s.w.finish(c, outcome{body: body, findings: fs})
}

// JSONArtifact names a built-in JSON artifact. Code outside this module cannot
// name the type, so pkg/bundle collectors cannot reach JSONSink.JSON (D-029).
type JSONArtifact int

// Built-in JSON artifacts.
const (
	// JSONCheckReport is check/check.json.
	JSONCheckReport JSONArtifact = iota + 1
	// JSONVersion is cluster/version.json.
	JSONVersion
	// JSONServerInfo is an Envoy server_info.json.
	JSONServerInfo
	// JSONCerts is an Envoy certs.json.
	JSONCerts
	// JSONConfigDump is an Envoy config_dump.json.
	JSONConfigDump
	// JSONServed is cluster/served.json.
	JSONServed
	// JSONCRDs is cluster/crds.json.
	JSONCRDs
)

// jsonWriter is a built-in JSON artifact's content type, size cap and redactor (D-026).
type jsonWriter struct {
	content string
	limit   func(Limits) int64
	redact  func([]byte, redact.Options) ([]byte, []redact.Finding, error)
}

func otherLimit(l Limits) int64      { return l.Other }
func configDumpLimit(l Limits) int64 { return l.ConfigDump }

var jsonWriters = map[JSONArtifact]jsonWriter{
	JSONCheckReport: {ContentJSON, otherLimit, redact.JSON},
	JSONVersion:     {ContentJSON, otherLimit, redact.JSON},
	JSONServerInfo:  {ContentJSON, otherLimit, redact.JSON},
	JSONCerts:       {ContentJSON, otherLimit, redact.JSON},
	JSONConfigDump:  {ContentConfigDump, configDumpLimit, redact.ConfigDump},
	JSONServed:      {ContentJSON, otherLimit, redact.JSON},
	JSONCRDs:        {ContentJSON, otherLimit, redact.JSON},
}

// errNoJSON is recorded when a JSON artifact reaches a Sink that cannot write it.
var errNoJSON = errors.New("not a built-in JSON artifact or sink")

// JSONSink is the Sink built-in collectors write their JSON artifacts through.
// Every Sink from Writer.Sink is one.
type JSONSink interface {
	pb.Sink
	// JSON writes built-in artifact a with that artifact's redactor.
	JSON(ctx context.Context, a JSONArtifact, p pb.Path, r io.Reader, src pb.Source) error
}

// WriteJSON writes built-in artifact a through s. If s is not a JSONSink,
// the item is recorded as failed.
func WriteJSON(ctx context.Context, s pb.Sink, a JSONArtifact, p pb.Path, r io.Reader, src pb.Source) error {
	js, ok := s.(JSONSink)
	if !ok {
		s.Error(p, src, errNoJSON)
		return errNoJSON
	}
	return js.JSON(ctx, a, p, r, src)
}

func (s *sink) JSON(ctx context.Context, a JSONArtifact, p pb.Path, r io.Reader, src pb.Source) error {
	jw, ok := jsonWriters[a]
	if !ok {
		s.Error(p, src, errNoJSON)
		return errNoJSON
	}
	c, err := s.w.begin(ctx, s.name, s.read, p, jw.content, src, false)
	if err != nil {
		return err
	}
	var check func([]byte) error
	if jw.content == ContentJSON {
		// Readers decode JSON items under the shared limits, so one over them is a gap here too.
		check = func(b []byte) error { return kgwbundle.ScanJSON(b, kgwbundle.DefaultJSONLimits) }
	}
	return s.w.structured(c, r, jw.limit(s.w.lim), jw.redact, check)
}

func (s *sink) Prometheus(ctx context.Context, p pb.Path, r io.Reader, src pb.Source) error {
	c, err := s.w.begin(ctx, s.name, s.read, p, ContentPrometheus, src, false)
	if err != nil {
		return err
	}
	return s.w.structured(c, r, s.w.lim.Metrics, redact.Prometheus, nil)
}

// Text stages redacted lines as they are read; a log (.log) is capped at the
// log cap, other text at the other cap.
func (s *sink) Text(ctx context.Context, p pb.Path, r io.Reader, src pb.Source) error {
	c, err := s.w.begin(ctx, s.name, s.read, p, ContentText, src, true)
	if err != nil {
		return err
	}
	limit := s.w.lim.Other
	if strings.HasSuffix(p[len(p)-1], ".log") {
		limit = s.w.lim.Log
	}
	// The reader's error, if any, is recorded as a truncation; errStop is ours.
	res, err := redact.Text(s.w.timed(c, r), lineSink{s.w, c}, limit-markerReserve, s.w.ro)
	if res.Reason == redact.ReasonReadError && errors.Is(err, context.DeadlineExceeded) {
		res.Reason = ReasonTimeout // the item's request timeout cut the stream
	}
	return s.w.finishText(c, res)
}

// omitStatus is the item status of each omission reason (D-027).
var omitStatus = map[pb.OmitReason]pb.ItemStatus{
	pb.OmitNotRunning: pb.ItemSkipped, pb.OmitNoInstall: pb.ItemSkipped, pb.OmitNoMetricsPort: pb.ItemDisabled,
}

func (s *sink) Omit(p pb.Path, src pb.Source, reason pb.OmitReason) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.sealed {
		return pb.ErrSealed
	}
	st, ok := omitStatus[reason]
	if !ok || pb.ValidatePath(p) != nil || src.Identity != "" {
		// Nothing is recorded, and the rejected values stay out of the error.
		return fmt.Errorf("%w: omission", pb.ErrInvalidPath)
	}
	s.w.addOmission(s.name, Item{Path: p.String(), CapturedAt: s.w.now(), Source: safeSource(src), Status: st, Reason: string(reason)})
	return nil
}

func (s *sink) Error(p pb.Path, src pb.Source, err error) {
	// Identity is output only (D-027); an error item is never re-read.
	src.Identity = ""
	text := s.w.errorText(err)
	path := p.String()
	if pb.ValidatePath(p) != nil {
		path = safePath(p)
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.sealed {
		return
	}
	// An error record names its list, so a failed LIST links to its outcome, or
	// keeps a GET's read window; a stream's window has no end here, so it is dropped.
	c := &call{collector: s.name, read: s.read}
	s.w.addCallRecord(c, Item{Path: path, CapturedAt: s.w.now(), Source: safeSource(src), Status: ItemStatus(err), Reason: text,
		Observed: c.observed()}, nil)
}

func (s *sink) Exclude(gk schema.GroupKind, reason pb.ExcludeReason) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.sealed {
		return pb.ErrSealed
	}
	group := pb.Core
	if gk.Group != "" {
		group = gk.Group
	}
	_, gerr := pb.Name(pb.Group, group)
	_, kerr := pb.Name(pb.Kind, gk.Kind)
	if gerr != nil || kerr != nil || !excludeReasons[reason] {
		// The rejected values are left out of the record and the error.
		s.w.addRecord(s.name, Item{Path: invalidPart, CapturedAt: s.w.now(), Status: pb.ItemFailed, Reason: ReasonInvalidExcl}, nil, nil)
		return fmt.Errorf("%w: exclusion", pb.ErrInvalidPath)
	}
	s.w.excl[Exclusion{Kind: group + "/" + gk.Kind, Reason: reason}]++
	return nil
}

// capWriter keeps up to max bytes; a write past that fails and sets over.
type capWriter struct {
	b    bytes.Buffer
	max  int64
	over bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	if int64(c.b.Len()+len(p)) > c.max {
		c.over = true
		return 0, errStop
	}
	return c.b.Write(p)
}

// encodeYAML streams v as YAML, in sigs.k8s.io/yaml's format, and stops once
// the output passes max; over reports that.
func encodeYAML(v any, max int64) (body []byte, over bool, err error) {
	cw := &capWriter{max: max}
	enc := yamlv2.NewEncoder(cw)
	if err = enc.Encode(v); err == nil {
		err = enc.Close()
	}
	if cw.over {
		return nil, true, nil
	}
	return cw.b.Bytes(), false, err
}
