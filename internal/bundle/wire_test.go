package bundle

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/print"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// populatedManifest sets every field, every Op and an out-of-range one.
func populatedManifest() Manifest {
	v := "5m"
	m := Manifest{
		Build:   BuildInfo{Version: "v0.2.0", Commit: "abc", Date: "2026-11-30"},
		Context: "kind-kgw", Server: "https://<redacted>",
		Flags: []FlagValue{{Name: "timeout", Value: &v}, {Name: "no-endpoints"}},
		Scope: pb.Scope{
			Namespace: "kgateway-system", AllControllers: true,
			Installs: []pb.Install{
				{Namespace: "kgateway-system", Deployment: "kgateway", Chosen: "flag", MetricsPort: 9092,
					Discovery: pb.DiscoveryScope{Mode: "selectors", Selectors: []string{"a=b"}, SelectorsOmitted: 2, Source: "s", Reason: "r",
						Unwatched: []string{"x"}, UnwatchedOmitted: 3}},
				{Namespace: "other", Deployment: "kgw"},
			},
			WorkloadNamespaces: []string{"gw"}, InstallsOmitted: 1, WorkloadNamespacesOmitted: 4,
			OutsideBound: []string{"backend"}, OutsideBoundOmitted: 5,
		},
		Window:       pb.Window{Start: t0.Add(-time.Hour), Since: t0.Add(-time.Minute), Tail: 10},
		Start:        t0,
		Sealed:       t0.Add(time.Second),
		End:          t0.Add(2 * time.Second),
		Finalization: "complete",
		Replicas: []pb.Replica{
			{Namespace: "gw", Pod: "p-0", UID: "u-0", Role: pb.RoleProxy, Owner: "gw/http", Identity: pb.IdentityAnnotation,
				Ready: true, Terminating: true, Phase: corev1.PodRunning,
				Containers: []pb.Container{{Name: "envoy", Init: true, Restarts: 2}}, StartTime: t0, MetricsPort: 19000, MetricsPortDeclared: true},
			{Namespace: "gw", Pod: "p-1", Role: pb.RoleController},
		},
		Collectors: []CollectorEntry{{Name: "c", Status: pb.CollectorPartial, Reason: "r", DurationMs: 5, Error: "e", Late: 1}},
		Excluded:   []Exclusion{{Kind: "core/Pod", Reason: pb.ExcludeOwnership, Count: 2}},

		ReplicasOmitted: 1, CollectorsOmitted: 2, ItemsOmitted: 3,
		MemberLimit: kgwbundle.MemberLimit{Limit: kgwbundle.MaxMembers, Refused: 7},
	}
	for op := pb.Op(0); op <= pb.OpCustom+1; op++ {
		m.Items = append(m.Items, Item{
			Path: "p/" + op.String(), Size: int64(op), ContentType: ContentText, CapturedAt: t0, Status: pb.ItemOK, Reason: "<r>", Redactions: 1,
			Source: pb.Source{Namespace: "gw", Pod: "p-0", UID: "u-0", Container: "envoy", Operation: op, Identity: pb.IdentityVerified},
		})
	}
	m.Items = append(m.Items, Item{Path: "zero-source", Status: pb.ItemDropped})
	return m
}

// unboundable is bigManifest with a context no list cut can fit into 4 KiB,
// so Bound falls back to the minimal manifest.
func unboundable() Manifest {
	m := bigManifest()
	m.Context = strings.Repeat("c", 8192)
	return m
}

// legacyEncode is the v0.1.1 encoding: the internal Manifest straight into the envelope.
func legacyEncode(t *testing.T, m Manifest) []byte {
	t.Helper()
	m.MemberLimit = kgwbundle.MemberLimit{}
	var b bytes.Buffer
	if err := print.Envelope(&b, print.FormatJSON, ManifestKind, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// dropItemKeys re-renders an envelope without the named keys of its item, with
// the writer's indent, so only those keys can differ.
func dropItemKeys(t *testing.T, b []byte, keys ...string) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out bytes.Buffer
	if err := copyJSON(dec, &out, 0, false, keys); err != nil {
		t.Fatal(err)
	}
	var ind bytes.Buffer
	if err := json.Indent(&ind, out.Bytes(), "", "  "); err != nil {
		t.Fatal(err)
	}
	ind.WriteByte('\n')
	return ind.Bytes()
}

// copyJSON copies one value from dec to out; inItem marks the envelope's item
// object, whose keys in drop are skipped.
func copyJSON(dec *json.Decoder, out *bytes.Buffer, depth int, inItem bool, drop []string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case json.Delim:
		end := map[json.Delim]json.Delim{'{': '}', '[': ']'}[v]
		out.WriteString(v.String())
		first := true
		for dec.More() {
			key := ""
			if v == '{' {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key = k.(string)
				if inItem && slices.Contains(drop, key) {
					if err := copyJSON(dec, &bytes.Buffer{}, depth+1, false, drop); err != nil {
						return err
					}
					continue
				}
			}
			if !first {
				out.WriteByte(',')
			}
			first = false
			if v == '{' {
				kb, _ := json.Marshal(key)
				out.Write(kb)
				out.WriteByte(':')
			}
			if err := copyJSON(dec, out, depth+1, depth == 0 && key == "item", drop); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		out.WriteString(end.String())
	case json.Number:
		out.WriteString(v.String())
	case nil:
		out.WriteString("null")
	default:
		vb, err := json.Marshal(v)
		if err != nil {
			return err
		}
		out.Write(vb)
	}
	return nil
}

// TestManifestWireBytes checks that the wire conversion changes the manifest
// only by the added keys, which come first and last in the item.
func TestManifestWireBytes(t *testing.T) {
	big := unboundable()
	Bound(&big, 4096)
	if !big.Truncated {
		t.Fatal("bigManifest did not bound to the minimal manifest")
	}
	cases := map[string]Manifest{
		"populated":                 populatedManifest(),
		"zero":                      {},
		"minimal":                   minimal(populatedManifest()),
		"bounded":                   big,
		"placeholder":               placeholder(populatedManifest()),
		"empty installs":            {Scope: pb.Scope{Installs: []pb.Install{}}},
		"empty workload namespaces": {Scope: pb.Scope{WorkloadNamespaces: []string{}}},
		"empty discovery lists":     {Scope: pb.Scope{Installs: []pb.Install{{Discovery: pb.DiscoveryScope{Selectors: []string{}, Unwatched: []string{}}}}}},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			var got bytes.Buffer
			if err := WriteManifest(&got, m); err != nil {
				t.Fatal(err)
			}
			want := legacyEncode(t, m)
			if stripped := dropItemKeys(t, got.Bytes(), "formatVersion", "memberLimit"); !bytes.Equal(stripped, want) {
				t.Fatalf("manifest differs beyond the added keys:\ngot:\n%s\nwant:\n%s", stripped, want)
			}
			var env struct {
				Item map[string]json.RawMessage `json:"item"`
			}
			if err := json.Unmarshal(got.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if string(env.Item["formatVersion"]) != "1" {
				t.Errorf("formatVersion = %s", env.Item["formatVersion"])
			}
			if !bytes.Contains(got.Bytes(), []byte("\"item\": {\n    \"formatVersion\": 1")) {
				t.Errorf("formatVersion is not the item's first key:\n%s", got.Bytes())
			}
			if m.MemberLimit != (kgwbundle.MemberLimit{}) {
				var ml kgwbundle.MemberLimit
				if err := json.Unmarshal(env.Item["memberLimit"], &ml); err != nil || ml != m.MemberLimit {
					t.Errorf("memberLimit = %s, want %+v", env.Item["memberLimit"], m.MemberLimit)
				}
			} else if _, ok := env.Item["memberLimit"]; ok {
				t.Errorf("zero memberLimit written: %s", env.Item["memberLimit"])
			}
		})
	}
}

// TestManifestWireDecode checks that the written manifest decodes into the
// wire types with the plain fields set.
func TestManifestWireDecode(t *testing.T) {
	var b bytes.Buffer
	if err := WriteManifest(&b, populatedManifest()); err != nil {
		t.Fatal(err)
	}
	var env struct {
		Item kgwbundle.Manifest `json:"item"`
	}
	if err := json.Unmarshal(b.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	m := env.Item
	if m.FormatVersion != 1 || m.MemberLimit != (kgwbundle.MemberLimit{Limit: 200000, Refused: 7}) {
		t.Errorf("formatVersion %d, memberLimit %+v", m.FormatVersion, m.MemberLimit)
	}
	if r := m.Replicas[0]; r.UID != "u-0" || r.Phase != "Running" || r.Role != "proxy" || r.Identity != "annotation" {
		t.Errorf("replica = %+v", r)
	}
	if s := m.Items[1].Source; s.Operation != "list" || s.UID != "u-0" || s.Identity != "verified" {
		t.Errorf("source = %+v", s)
	}
	if s := m.Items[0].Source; s.Operation != "" {
		t.Errorf("unset Op = %q", s.Operation)
	}
	if s := m.Items[len(m.Items)-2].Source; s.Operation != "Op(13)" {
		t.Errorf("out-of-range Op = %q", s.Operation)
	}
	if m.Collectors[0].Status != kgwbundle.CollectorPartial || m.Excluded[0].Reason != "ownership" {
		t.Errorf("collectors %+v, excluded %+v", m.Collectors, m.Excluded)
	}
	if s := m.Scope; !slices.Equal(s.OutsideBound, []string{"backend"}) || s.OutsideBoundOmitted != 5 {
		t.Errorf("scope outsideBound %v (+%d)", s.OutsideBound, s.OutsideBoundOmitted)
	}
}

// TestManifestBoundKeepsMemberLimit checks that the minimal manifest keeps the
// member limit, like the omission counters.
func TestManifestBoundKeepsMemberLimit(t *testing.T) {
	m := unboundable()
	m.MemberLimit = kgwbundle.MemberLimit{Limit: kgwbundle.MaxMembers, Refused: 5}
	Bound(&m, 4096)
	if !m.Truncated || m.MemberLimit != (kgwbundle.MemberLimit{Limit: 200000, Refused: 5}) {
		t.Errorf("truncated %v, memberLimit %+v", m.Truncated, m.MemberLimit)
	}
}

// TestWirePayloadPaths keeps the module's typed payload paths equal to the writer's.
func TestWirePayloadPaths(t *testing.T) {
	for want, p := range map[string]pb.Path{
		kgwbundle.ServedPath: {pb.ClusterDir, pb.ServedFile},
		kgwbundle.CRDsPath:   {pb.ClusterDir, pb.CRDsFile},
		kgwbundle.CheckPath:  {pb.CheckDir, pb.CheckFile},
	} {
		if p.String() != want {
			t.Errorf("writer path %s, module path %s", p, want)
		}
	}
}

// TestWireMetadataPaths keeps the module's metadata paths equal to the writer's footers.
func TestWireMetadataPaths(t *testing.T) {
	want := [...]string{pb.ManifestFile, pb.ErrorsFile, pb.RedactionsFile, pb.RunLogFile}
	if kgwbundle.MetadataFiles != want {
		t.Errorf("kgwbundle.MetadataFiles = %v, want %v", kgwbundle.MetadataFiles, want)
	}
}
