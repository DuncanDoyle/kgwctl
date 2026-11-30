package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/bundle/bundletest"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// stageTexts stages n one-line text items, one per Pod directory.
func stageTexts(t *testing.T, h *harness, n int) {
	t.Helper()
	s := h.w.Sink("c")
	for i := range n {
		if err := s.Text(bg, pb.Path{pb.ProxiesDir, "gw", fmt.Sprintf("p-%d", i), pb.StatsFile}, strings.NewReader("x\n"), pb.Source{}); err != nil {
			t.Fatal(err)
		}
	}
}

// wireManifest decodes the archive's manifest.json into the wire types.
func wireManifest(t *testing.T, a bundletest.Archive) kgwbundle.Manifest {
	t.Helper()
	b, ok := a.File(pb.ManifestFile)
	if !ok {
		t.Fatal("no manifest.json")
	}
	var env struct {
		Item kgwbundle.Manifest `json:"item"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	return env.Item
}

func TestMemberLimitSmall(t *testing.T) {
	for _, tc := range []struct{ staged, refused int }{{3, 0}, {4, 1}, {6, 3}} {
		t.Run(fmt.Sprint(tc.staged), func(t *testing.T) {
			h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
			h.w.maxPayload = 3
			stageTexts(t, h, tc.staged)
			a := h.finish(t, Manifest{})
			if n := len(a.Members); n != 3+len(kgwbundle.MetadataFiles) {
				t.Errorf("members = %d, want 7", n)
			}
			m := wireManifest(t, a)
			if m.MemberLimit != (kgwbundle.MemberLimit{Limit: 200000, Refused: tc.refused}) {
				t.Errorf("memberLimit = %+v, want refused %d", m.MemberLimit, tc.refused)
			}
			dropped := 0
			for _, it := range m.Items {
				if it.Status == kgwbundle.ItemDropped && it.Reason == ReasonMemberLimit {
					dropped++
				}
			}
			if dropped != tc.refused {
				t.Errorf("items dropped for the member limit = %d, want %d", dropped, tc.refused)
			}
		})
	}
}

// TestMemberLimitBoundary writes one payload item past the real limit and
// reads the archive back: 200 000 members, one refused.
func TestMemberLimitBoundary(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 200 000 members")
	}
	h := newHarness(t, mustLimits(t, 512<<20), redact.Options{}, "")
	stageTexts(t, h, 199997)
	a := h.finish(t, Manifest{})
	if n := len(a.Members); n != 200000 {
		t.Errorf("members = %d, want 200000", n)
	}
	m := wireManifest(t, a)
	if m.FormatVersion != 1 || m.MemberLimit != (kgwbundle.MemberLimit{Limit: 200000, Refused: 1}) {
		t.Errorf("formatVersion %d, memberLimit %+v", m.FormatVersion, m.MemberLimit)
	}
	refused := 0
	for _, it := range h.w.Items() {
		if it.Status == pb.ItemDropped {
			if it.Reason != ReasonMemberLimit {
				t.Errorf("item %s dropped for %q", it.Path, it.Reason)
			}
			refused++
		}
	}
	if refused != 1 {
		t.Errorf("refused items = %d, want 1", refused)
	}
	if eb, _ := a.File(pb.ErrorsFile); !bytes.Contains(eb, []byte(ReasonMemberLimit)) {
		t.Errorf("errors.txt does not list the refused item")
	}
	// The reader accepts the writer's largest member count.
	b := readBack(t, h)
	committed := 0
	for _, it := range m.Items {
		if _, _, ok := b.Committed(it.Path); ok {
			committed++
		}
	}
	if committed+len(b.Unlisted()) != kgwbundle.MaxPayloadMembers || b.Omissions().MemberLimit.Refused != 1 {
		t.Errorf("committed %d, unlisted %d, omissions %+v", committed, len(b.Unlisted()), b.Omissions())
	}
}

// TestPlaceholderManifestWire checks that the placeholder manifest keeps the
// format version and the member limit.
func TestPlaceholderManifestWire(t *testing.T) {
	l := smallLimits()
	l.Manifest = 2048
	h := newHarness(t, l, redact.Options{}, "")
	for i := range 40 {
		group := fmt.Sprintf("g%d.", i) + strings.Repeat("a", 200) + ".io"
		if err := h.w.Sink("c").Exclude(schema.GroupKind{Group: group, Kind: "Route"}, pb.ExcludeScope); err != nil {
			t.Fatal(err)
		}
	}
	h.w.maxPayload = 0
	stageTexts(t, h, 1)
	h.w.Seal()
	m := wireManifest(t, h.finish(t, Manifest{Finalization: "complete"}))
	if !m.Truncated || len(m.Excluded) != 0 {
		t.Fatalf("not the placeholder manifest: %+v", m)
	}
	if m.FormatVersion != 1 || m.MemberLimit != (kgwbundle.MemberLimit{Limit: 200000, Refused: 1}) {
		t.Errorf("formatVersion %d, memberLimit %+v", m.FormatVersion, m.MemberLimit)
	}
}
