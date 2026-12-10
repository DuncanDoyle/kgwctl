package bundle

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// record is one item outcome; e holds the staged body of an ok item.
type record struct {
	collector string
	seq       int
	item      Item
	findings  []redact.Finding
	fomit     int // distinct findings past maxFileFindings
	e         *entry
	omit      bool // an intentional omission: never degrades or reaches errors.txt
	// list is the list whose objects the item holds, objects how many.
	list    *listState
	objects int
}

// maxFileFindings caps the distinct findings kept per item.
const maxFileFindings = 4096

// findingSet sums findings per rule and location as they arrive, keeping at
// most maxFileFindings entries; total counts every redaction.
type findingSet struct {
	list    []redact.Finding
	idx     map[redact.Finding]int
	omitted int
	total   int
}

func (s *findingSet) add(fs []redact.Finding) {
	for _, f := range fs {
		s.total += f.Count
		k := redact.Finding{Rule: f.Rule, Location: f.Location}
		if i, ok := s.idx[k]; ok {
			s.list[i].Count += f.Count
			continue
		}
		if len(s.list) >= maxFileFindings {
			s.omitted++
			continue
		}
		if s.idx == nil {
			s.idx = map[redact.Finding]int{}
		}
		s.idx[k] = len(s.list)
		s.list = append(s.list, f)
	}
}

// call is one Sink write in flight.
type call struct {
	ctx       context.Context // bounds the Pod re-read
	collector string
	path      pb.Path
	key       string
	ctype     string
	src       pb.Source
	text      bool
	e         entry
	lines     int
	found     findingSet      // of the staged lines, or the structured body
	tail      *redact.Finding // pem-tail as of the last staged line; Seal adds it
	late      bool            // in flight at Seal; the result is discarded
	kept      *record         // a text item kept at Seal
	dropErr   error           // staging failed mid-stream
	// done marks a text item fully read and awaiting its re-read, with its reason.
	done       bool
	doneReason string
	// read is the write's list or read window; lastRead the time of its last body read.
	read     read
	lastRead atomic.Pointer[time.Time]
}

// safePath renders p for a record, with every component that fails
// validation replaced, so no unvalidated value reaches the manifest.
func safePath(p pb.Path) string {
	if len(p) == 0 {
		return invalidPart
	}
	parts := make([]string, 0, len(p))
	for i, c := range p {
		if i == 8 {
			parts = append(parts, invalidPart)
			break
		}
		if pb.ValidatePath(pb.Path{"x", c}) != nil {
			c = invalidPart
		}
		parts = append(parts, c)
	}
	return strings.Join(parts, "/")
}

// addRecord appends an item outcome; the caller holds w.mu. Past
// maxFailRecords for a collector, a record that is not ok is only counted.
func (w *Writer) addRecord(collector string, it Item, fs []redact.Finding, e *entry) *record {
	w.noteGrant(it)
	if it.Status != pb.ItemOK {
		if w.failN[collector] >= maxFailRecords {
			w.failOmit[collector]++
			return nil
		}
		w.failN[collector]++
	}
	w.seq++
	for _, f := range fs {
		it.Redactions += f.Count
	}
	if e != nil {
		it.Size = e.size
	}
	r := &record{collector: collector, seq: w.seq, item: it, findings: fs, e: e}
	w.records = append(w.records, r)
	return r
}

// addCallRecord records c's outcome as it, linked to c's list; the caller
// holds w.mu. A member write of a list counts as ended either way.
func (w *Writer) addCallRecord(c *call, it Item, e *entry) *record {
	r := w.addRecord(c.collector, it, nil, e)
	if l := c.read.list; l != nil {
		l.ended++
		if r != nil {
			r.list, r.objects = l, c.read.objects
		}
	}
	return r
}

// addOmission appends an omission record; the caller holds w.mu. Omissions
// have their own maxFailRecords bound per collector, apart from failures.
func (w *Writer) addOmission(collector string, it Item) {
	if w.omitN[collector] >= maxFailRecords {
		w.omitOver[collector]++
		return
	}
	w.omitN[collector]++
	w.seq++
	w.records = append(w.records, &record{collector: collector, seq: w.seq, item: it, omit: true})
}

func (c *call) item(w *Writer) Item {
	return Item{Path: c.path.String(), ContentType: c.ctype, CapturedAt: w.now(), Source: safeSource(c.src), Observed: c.observed()}
}

// uidRe is a Kubernetes UID: hex digits and dashes.
var uidRe = regexp.MustCompile(`^[0-9a-fA-F-]{1,64}$`)

// safeSource replaces every Source name that fails validation and clears an
// unknown identity, so no unvalidated value reaches the manifest.
func safeSource(s pb.Source) pb.Source {
	check := func(v *string, k pb.NameKind) {
		if *v != "" {
			if _, err := pb.Name(k, *v); err != nil {
				*v = invalidPart
			}
		}
	}
	check(&s.Namespace, pb.Namespace)
	check(&s.Pod, pb.Object)
	check(&s.Container, pb.ContainerName)
	if s.UID != "" && !uidRe.MatchString(string(s.UID)) {
		s.UID = invalidPart
	}
	if !identities[s.Identity] {
		s.Identity = ""
	}
	return s
}
