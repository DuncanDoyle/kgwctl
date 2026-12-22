package bundlecmd_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/DuncanDoyle/snellius/pkg/offline"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/app/apptest"
	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
)

// conformanceDir is the kgwbundle module's testdata/conformance.
func conformanceDir(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/DuncanDoyle/kgwbundle").Output()
	if err != nil {
		t.Fatalf("go list kgwbundle: %v", err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "testdata", "conformance")
}

// conformance returns the archive at rel below testdata/conformance, such as "writer/clean".
func conformance(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(conformanceDir(t), rel+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// manifestEdit edits a decoded manifest item and the members below the root.
// A nil member value removes the member.
type manifestEdit func(m map[string]any, members map[string][]byte)

// repack rewrites the conformance archive rel with edit applied. The size of
// every ok item whose member exists is set to the member's length.
func repack(t *testing.T, rel string, edit manifestEdit) []byte {
	t.Helper()
	return repackArchive(t, conformance(t, rel), edit)
}

// repackArchive is repack on the archive bytes.
func repackArchive(t *testing.T, archive []byte, edit manifestEdit) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var root string
	var order []string
	members := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		r, name, _ := strings.Cut(h.Name, "/")
		root = r
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, name)
		members[name] = data
	}
	var env map[string]any
	if err := json.Unmarshal(members["manifest.json"], &env); err != nil {
		t.Fatal(err)
	}
	m := env["item"].(map[string]any)
	edit(m, members)
	items, _ := m["items"].([]any)
	for _, it := range items {
		item := it.(map[string]any)
		if data, ok := members[item["path"].(string)]; ok && data != nil && item["status"] == "ok" {
			item["size"] = len(data)
		}
	}
	if members["manifest.json"], err = json.Marshal(env); err != nil {
		t.Fatal(err)
	}
	for name := range members {
		if !slices.Contains(order, name) {
			order = append(order, name)
		}
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, name := range order {
		data := members[name]
		if data == nil {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: root + "/" + name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Manifest edit helpers.

func items(m map[string]any) []any {
	s, _ := m["items"].([]any)
	return s
}

// setItem sets fields on the record of path.
func setItem(t *testing.T, m map[string]any, path string, fields map[string]any) {
	t.Helper()
	for _, it := range items(m) {
		if item := it.(map[string]any); item["path"] == path {
			for k, v := range fields {
				item[k] = v
			}
			return
		}
	}
	t.Fatalf("no record of %s", path)
}

// dropItems removes the records whose path matches.
func dropItems(m map[string]any, match func(path string) bool) {
	var kept []any
	for _, it := range items(m) {
		if !match(it.(map[string]any)["path"].(string)) {
			kept = append(kept, it)
		}
	}
	m["items"] = kept
}

func setCollector(t *testing.T, m map[string]any, name, status, reason string) {
	t.Helper()
	cs, _ := m["collectors"].([]any)
	for _, c := range cs {
		if e := c.(map[string]any); e["name"] == name {
			e["status"] = status
			if reason != "" {
				e["reason"] = reason
			}
			return
		}
	}
	t.Fatalf("no collector %s", name)
}

// Paths of the writer/clean fixture.
const (
	analyzeDump    = "proxies/kgateway-system/http-a/config_dump.json"
	analyzeStats   = "proxies/kgateway-system/http-a/stats.txt"
	analyzeCheck   = "check/check.json"
	analyzeReplica = "kgateway-system/http-a"
	analyzeMembers = 30 // payload members of writer/clean
	checkFindings  = `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Check","item":{"generatedAt":"2026-01-02T03:04:05Z",` +
		`"installs":[{"install":{"id":"kgateway-system.kgateway","namespace":"kgateway-system","name":"kgateway"},"state":"degraded",` +
		`"counts":{"error":0,"warning":%d,"info":1},"findings":[%s{"id":"i1","code":"KGWUI-021","severity":"info",` +
		`"resource":{"group":"gateway.networking.k8s.io","kind":"Gateway","namespace":"kgateway-system","name":"http"},"message":"An info finding."}]}]}}`
	warningFinding = `{"id":"w1","code":"KGWUI-013","severity":"warning","resource":{"group":"gateway.networking.k8s.io",` +
		`"kind":"HTTPRoute","namespace":"default","name":"example"},"message":"A warning finding."},`
)

// invalidInventory is the gap of a proxy inventory outcome without a valid count or status.
var invalidInventory = gap{Kind: "manifest", Subject: "proxyInventory", Reason: "invalid"}

// emptyListWith is writer/proxy-list-empty with pi as its proxy inventory outcome.
func emptyListWith(t *testing.T, pi map[string]any) []byte {
	return repack(t, "writer/proxy-list-empty", func(m map[string]any, _ map[string][]byte) { m["proxyInventory"] = pi })
}

// checkEnvelope is a Check envelope of the current schema around item.
func checkEnvelope(item string) string {
	return `{"schemaVersion":"kgwctl.kgateway.dev/v1alpha2","kind":"Check","item":` + item + `}`
}

// unusableReport are the gaps of a recorded report that is not usable.
var unusableReport = []gap{{Kind: "unusable", Reason: "not evidence", Count: 1},
	{Kind: "check-report", Subject: analyzeCheck, Reason: "payload does not have the required shape"}}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// findingsReport is a recorded report with an info finding, and a warning when warning is set.
func findingsReport(warning bool) string {
	if warning {
		return fmt.Sprintf(checkFindings, 1, warningFinding)
	}
	return fmt.Sprintf(checkFindings, 0, "")
}

// withCheckReport replaces the recorded check report.
func withCheckReport(report string) manifestEdit {
	return func(_ map[string]any, members map[string][]byte) { members[analyzeCheck] = []byte(report) }
}

func both(edits ...manifestEdit) manifestEdit {
	return func(m map[string]any, members map[string][]byte) {
		for _, e := range edits {
			e(m, members)
		}
	}
}

// analyzeResult is one bundle analyze run.
type analyzeResult struct {
	code           int
	stdout, stderr string
}

// analyze runs bundle analyze on archive, from a file or from stdin, without a kubeconfig flag.
func analyze(t *testing.T, archive []byte, stdin bool, args ...string) analyzeResult {
	t.Helper()
	var out, errb bytes.Buffer
	root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
	src := "-"
	if stdin {
		root.SetIn(bytes.NewReader(archive))
	} else {
		src = filepath.Join(t.TempDir(), "bundle.tar.gz")
		if err := os.WriteFile(src, archive, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code := apptest.Run(root, append([]string{"bundle", "analyze", src}, args...)...)
	return analyzeResult{code: code, stdout: out.String(), stderr: errb.String()}
}

// gap is one coverage gap as the envelope has it.
type gap struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Count   int    `json:"count,omitempty"`
}

// analysisEnvelope is the part of the BundleAnalysis envelope the exit tests read.
type analysisEnvelope struct {
	SchemaVersion string `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Item          struct {
		Coverage struct {
			Verdict string `json:"verdict"`
			Gaps    []gap  `json:"gaps"`
		} `json:"coverage"`
		Recorded struct {
			Usable bool `json:"usable"`
		} `json:"recorded"`
		Proxies []struct {
			Usable    bool `json:"usable"`
			Listeners []struct {
				Status string `json:"status"`
			} `json:"listeners"`
		} `json:"proxies"`
	} `json:"item"`
}

func decodeAnalysis(t *testing.T, out string) analysisEnvelope {
	t.Helper()
	var e analysisEnvelope
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, out)
	}
	return e
}

// TestBundleAnalyzeExit pins design §3.3: each gap kind alone exits 2, a
// finding exits 1 even beside a gap, and a whole bundle without one exits 0.
func TestBundleAnalyzeExit(t *testing.T) {
	recordsGap := func(n int) gap { return gap{Kind: "records", Reason: "status not ok", Count: n} }
	partial := func(name string) gap { return gap{Kind: "collector", Subject: name, Reason: "partial"} }
	replicaGap := func(reason string) gap { return gap{Kind: "replica", Subject: analyzeReplica, Reason: reason} }
	isLog := func(p string) bool { return strings.Contains(p, "/logs/") }
	cases := []struct {
		name    string
		archive func(t *testing.T) []byte
		want    int
		gaps    []gap
		// unreadable means R3: no envelope, and stderr holds reason.
		unreadable bool
		reason     string
	}{
		// An exact repeat in the saved item: JSON would keep both, YAML one.
		{name: "check report with a repeated unknown field", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[],"extra":1,"extra":2}`)))
			}},
		{name: "check report with a repeated unknown field in a finding", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[{"counts":{"error":0,"warning":0,"info":1},`+
					`"findings":[{"id":"i","severity":"info","future":1,"future":2}]}]}`)))
			}},
		{name: "clean", want: 0, archive: func(t *testing.T) []byte { return conformance(t, "writer/clean") }},
		{name: "empty proxy list", want: 0, archive: func(t *testing.T) []byte { return conformance(t, "writer/proxy-list-empty") }},
		{name: "cut manifest", want: 2, gaps: []gap{{Kind: "manifest", Subject: "items", Reason: "cut", Count: 2}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, _ map[string][]byte) { m["itemsOmitted"] = 2 })
			}},
		{name: "placeholder manifest", want: 2,
			gaps: []gap{{Kind: "unlisted", Reason: "no record commits the member", Count: analyzeMembers},
				{Kind: "manifest", Subject: "truncated", Reason: "minimal or placeholder manifest"},
				{Kind: "check-report", Subject: analyzeCheck, Reason: "no record"}},
			archive: func(t *testing.T) []byte {
				// The writer's placeholder keeps the times, finalization, member limit and proxy inventory only.
				return repack(t, "writer/clean", func(m map[string]any, _ map[string][]byte) {
					for k := range m {
						switch k {
						case "formatVersion", "start", "sealed", "end", "finalization", "memberLimit", "proxyInventory":
						default:
							delete(m, k)
						}
					}
					m["truncated"] = true
				})
			}},
		{name: "check report missing", want: 2, gaps: []gap{{Kind: "check-report", Subject: analyzeCheck, Reason: "no record"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
					dropItems(m, func(p string) bool { return p == analyzeCheck })
					members[analyzeCheck] = nil
				})
			}},
		{name: "check report incomplete", want: 2, gaps: []gap{{Kind: "check-report", Subject: analyzeCheck, Reason: "incomplete", Count: 1}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[],"incomplete":[{"input":"pods","state":"denied"}]}`)))
			}},
		// R21: an unknown severity makes the report unusable, never a finding.
		{name: "check report with an unknown severity", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[{"counts":{"error":0,"warning":0,"info":0},"findings":[{"severity":"fatal"}]}]}`)))
			}},
		// Stored counts that disagree with the findings never make or hide a finding.
		{name: "stored warning without a finding entry", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[{"counts":{"error":0,"warning":1,"info":0},"findings":[]}]}`)))
			}},
		{name: "known field of the wrong type", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(checkEnvelope(`{"installs":[{"counts":{"error":0,"warning":0,"info":0},"findings":[],"checks":7}]}`)))
			}},
		{name: "unknown check schema version", want: 2, gaps: unusableReport,
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", withCheckReport(strings.Replace(findingsReport(true), "v1alpha2", "v9", 1)))
			}},
		// R20: an entry listed in part, filesOmitted 0.
		{name: "redactions entry listed in part", want: 2, gaps: []gap{{Kind: "metadata", Subject: "redactions.json", Reason: "partial"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(_ map[string]any, members map[string][]byte) {
					var r struct {
						Files        []map[string]any `json:"files"`
						FilesOmitted int              `json:"filesOmitted"`
					}
					if err := json.Unmarshal(members["redactions.json"], &r); err != nil || len(r.Files) == 0 {
						t.Fatalf("redactions.json: %v", err)
					}
					r.Files[len(r.Files)-1]["findingsOmitted"] = 1
					members["redactions.json"] = must(json.Marshal(r))
				})
			}},
		// T4: without the inventory outcome, a missing inventory can't pass for an empty one.
		{name: "proxy inventory not recorded", want: 2, gaps: []gap{{Kind: "manifest", Subject: "proxyInventory", Reason: "not recorded"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, _ map[string][]byte) { delete(m, "proxyInventory") })
			}},
		{name: "proxy list empty without its outcome", want: 2, gaps: []gap{{Kind: "manifest", Subject: "proxyInventory", Reason: "not recorded"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/proxy-list-empty", func(m map[string]any, _ map[string][]byte) { delete(m, "proxyInventory") })
			}},
		// N1: the success marker needs an explicit, non-negative count.
		{name: "proxy list empty, count absent", want: 2, gaps: []gap{invalidInventory},
			archive: func(t *testing.T) []byte { return emptyListWith(t, map[string]any{"status": "ok"}) }},
		{name: "proxy list empty, count null", want: 2, gaps: []gap{invalidInventory},
			archive: func(t *testing.T) []byte { return emptyListWith(t, map[string]any{"status": "ok", "replicas": nil}) }},
		{name: "proxy list empty, count negative", want: 2, gaps: []gap{invalidInventory},
			archive: func(t *testing.T) []byte { return emptyListWith(t, map[string]any{"status": "ok", "replicas": -1}) }},
		// N2: a negative counter can't skip the count check; the manifest is unreadable.
		{name: "proxy list empty, count 1, replicas omitted -1", want: 2, unreadable: true, reason: "replicasOmitted is -1",
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/proxy-list-empty", func(m map[string]any, _ map[string][]byte) {
					m["proxyInventory"] = map[string]any{"status": "ok", "replicas": 1}
					m["replicasOmitted"] = -1
				})
			}},
		{name: "proxy list empty, count 1", want: 2,
			gaps:    []gap{{Kind: "manifest", Subject: "proxyInventory", Reason: "replica count differs", Count: 1}},
			archive: func(t *testing.T) []byte { return emptyListWith(t, map[string]any{"status": "ok", "replicas": 1}) }},
		{name: "collector not recorded", want: 2, gaps: []gap{{Kind: "collector", Subject: "proxy-admin", Reason: "not recorded"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, _ map[string][]byte) {
					cs, _ := m["collectors"].([]any)
					m["collectors"] = slices.DeleteFunc(cs, func(c any) bool { return c.(map[string]any)["name"] == "proxy-admin" })
				})
			}},
		{name: "replica with a denied dump", want: 2, gaps: []gap{recordsGap(1), partial("proxy-admin"), replicaGap("not committed")},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
					setItem(t, m, analyzeDump, map[string]any{"status": "denied", "reason": "403 Forbidden (Forbidden)", "size": 0})
					setCollector(t, m, "proxy-admin", "partial", "")
					members[analyzeDump] = nil
				})
			}},
		{name: "missing listener section", want: 2, gaps: []gap{replicaGap("no listeners section")},
			archive: func(t *testing.T) []byte { return conformance(t, "writer/listener-section-missing") }},
		{name: "undecodable listener section", want: 2, gaps: []gap{replicaGap("listeners section did not decode")},
			archive: func(t *testing.T) []byte { return conformance(t, "writer/listener-section-undecodable") }},
		{name: "failed proxy inventory", want: 2, gaps: []gap{recordsGap(1), {Kind: "manifest", Subject: "proxyInventory", Reason: "failed"}},
			archive: func(t *testing.T) []byte { return conformance(t, "writer/proxy-inventory-failed") }},
		// Stats are not evaluated, but the conservative rule makes any non-ok record a gap.
		{name: "failed stats with a usable dump", want: 2, gaps: []gap{recordsGap(1), partial("proxy-admin")},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
					setItem(t, m, analyzeStats, map[string]any{"status": "failed", "reason": "connection reset", "size": 0})
					setCollector(t, m, "proxy-admin", "partial", "")
					members[analyzeStats] = nil
				})
			}},
		{name: "omissions confined to logs", want: 2, gaps: []gap{recordsGap(2), partial("logs")},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
					for _, it := range items(m) {
						if item := it.(map[string]any); isLog(item["path"].(string)) {
							item["status"], item["reason"], item["size"] = "dropped", "over the size budget", 0
							members[item["path"].(string)] = nil
						}
					}
					setCollector(t, m, "logs", "partial", "")
				})
			}},
		{name: "skip logs", want: 2, gaps: []gap{{Kind: "collector", Subject: "logs", Reason: "skipped"}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", func(m map[string]any, members map[string][]byte) {
					for _, it := range items(m) {
						if p := it.(map[string]any)["path"].(string); isLog(p) {
							members[p] = nil
						}
					}
					dropItems(m, isLog)
					setCollector(t, m, "logs", "skipped", "flag")
				})
			}},
		{name: "info finding only", want: 0, archive: func(t *testing.T) []byte {
			return repack(t, "writer/clean", withCheckReport(findingsReport(false)))
		}},
		{name: "recorded warning", want: 1, archive: func(t *testing.T) []byte {
			return repack(t, "writer/clean", withCheckReport(findingsReport(true)))
		}},
		{name: "recorded warning and a gap", want: 1, gaps: []gap{{Kind: "manifest", Subject: "items", Reason: "cut", Count: 3}},
			archive: func(t *testing.T) []byte {
				return repack(t, "writer/clean", both(
					withCheckReport(findingsReport(true)),
					func(m map[string]any, _ map[string][]byte) { m["itemsOmitted"] = 3 }))
			}},
		{name: "rejected listener", want: 1, archive: func(t *testing.T) []byte { return conformance(t, "writer/rejected-listener") }},
		{name: "active listener with error_state", want: 1,
			archive: func(t *testing.T) []byte { return conformance(t, "writer/listener-error-state") }},
		{name: "listener error beside a skipped entry", want: 1, gaps: []gap{replicaGap("listener entries skipped")},
			archive: func(t *testing.T) []byte { return conformance(t, "writer/listener-malformed-and-error-state") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive := tc.archive(t)
			for _, format := range []string{"text", "json", "yaml"} {
				r := analyze(t, archive, false, "-o", format)
				if r.code != tc.want {
					t.Errorf("-o %s: exit %d, want %d\nstderr: %s", format, r.code, tc.want, r.stderr)
				}
				if (r.stdout == "") != tc.unreadable {
					t.Errorf("-o %s: stdout %d bytes, unreadable %v", format, len(r.stdout), tc.unreadable)
				}
				// R3: the reason is on stderr.
				if tc.unreadable && !strings.Contains(r.stderr, tc.reason) {
					t.Errorf("-o %s: stderr %q lacks %q", format, r.stderr, tc.reason)
				}
			}
			if tc.unreadable {
				return
			}
			e := decodeAnalysis(t, analyze(t, archive, false, "-o", "json").stdout)
			if e.Item.Coverage.Gaps == nil {
				t.Fatal("no gaps list in the envelope")
			}
			// These cases pin the §3.3 gaps; an edited archive can add offline gaps (§15.6), pinned in bundleview.
			all := e.Item.Coverage.Gaps
			gaps := slices.DeleteFunc(slices.Clone(all), func(g gap) bool { return g.Kind == "offline" })
			want := tc.gaps
			if want == nil {
				want = []gap{}
			}
			if !reflect.DeepEqual(gaps, want) {
				t.Errorf("gaps:\n got %+v\nwant %+v", gaps, want)
			}
			// The verdict follows every gap, offline ones included.
			wantVerdict := "complete"
			if len(all) > 0 {
				wantVerdict = "incomplete"
			}
			if e.Item.Coverage.Verdict != wantVerdict {
				t.Errorf("verdict = %q, want %q", e.Item.Coverage.Verdict, wantVerdict)
			}
		})
	}
}

// TestBundleAnalyzeListenerListLost: a listener list that is not a list beside
// a skipped entry leaves the evidence incomplete with an unknown skipped count.
func TestBundleAnalyzeListenerListLost(t *testing.T) {
	const dump = `{"configs":[{"@type":"type.googleapis.com/envoy.admin.v3.ListenersConfigDump",` +
		`"dynamic_listeners":{"name":"listener~8080"},"static_listeners":[` +
		`{"listener":{"name":"admin"},"last_updated":"2026-01-02T03:00:00Z"},{"listener":"x"}]}]}`
	archive := repack(t, "writer/clean", func(_ map[string]any, members map[string][]byte) {
		members[analyzeDump] = []byte(dump)
	})
	r := analyze(t, archive, false, "-o", "json")
	if r.code != 2 {
		t.Errorf("exit %d, want 2\nstderr: %s", r.code, r.stderr)
	}
	want := gap{Kind: "replica", Subject: analyzeReplica, Reason: "listener entries skipped"}
	if e := decodeAnalysis(t, r.stdout); !slices.Contains(e.Item.Coverage.Gaps, want) || e.Item.Coverage.Verdict != "incomplete" {
		t.Errorf("coverage = %+v, want incomplete with %+v", e.Item.Coverage, want)
	}
	var env struct {
		Item struct {
			Proxies []struct {
				Usable    bool            `json:"usable"`
				Listeners []any           `json:"listeners"`
				Sections  json.RawMessage `json:"sections"`
			} `json:"proxies"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	ps := env.Item.Proxies
	if len(ps) != 1 || !ps[0].Usable || len(ps[0].Listeners) != 1 {
		t.Fatalf("proxies = %+v, want one usable proxy with one listener", ps)
	}
	var s map[string]any
	if err := json.Unmarshal(ps[0].Sections, &s); err != nil {
		t.Fatal(err)
	}
	// The skipped count is unknown, so it is null rather than the one skipped entry.
	if v, ok := s["skipped"]; !ok || v != nil || s["eligible"] != true || s["complete"] != false {
		t.Errorf("sections = %v, want skipped null, eligible and not complete", s)
	}
}

// TestBundleAnalyzeUnreadable pins R2 and R3: exit 2, empty stdout, the
// reason on stderr, for every hostile fixture and output format.
func TestBundleAnalyzeUnreadable(t *testing.T) {
	dir := filepath.Join(conformanceDir(t), "hostile")
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("hostile fixtures: %v", err)
	}
	for _, name := range names {
		base := strings.TrimSuffix(filepath.Base(name), ".json")
		t.Run(base, func(t *testing.T) {
			var want struct {
				Error    string `json:"error"`
				MaxTotal int64  `json:"maxTotal"`
			}
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &want); err != nil {
				t.Fatal(err)
			}
			archive := conformance(t, "hostile/"+base)
			var args []string
			if want.MaxTotal > 0 {
				args = []string{"--max-size", strconv.FormatInt(want.MaxTotal, 10)}
			}
			for _, format := range []string{"text", "json", "yaml"} {
				for _, stdin := range []bool{false, true} {
					r := analyze(t, archive, stdin, append([]string{"-o", format}, args...)...)
					if r.code != 2 || r.stdout != "" {
						t.Errorf("-o %s stdin=%v: exit %d, stdout %q; want 2 and empty", format, stdin, r.code, r.stdout)
					}
					wantErr := want.Error
					if wantErr == "bundle format too new" {
						wantErr = "bundle format 2 is newer than this kgwctl supports"
					}
					if !strings.Contains(r.stderr, wantErr) {
						t.Errorf("-o %s stdin=%v: stderr %q lacks %q", format, stdin, r.stderr, wantErr)
					}
				}
			}
		})
	}
}

// TestBundleAnalyzeMaxSize applies --max-size to a readable archive too.
func TestBundleAnalyzeMaxSize(t *testing.T) {
	archive := conformance(t, "writer/clean")
	r := analyze(t, archive, true, "--max-size", "64Ki")
	if r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "archive over the total size cap") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	for _, bad := range []string{"0", "-1", "lots"} {
		r := analyze(t, archive, false, "--max-size", bad)
		if r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "--max-size") {
			t.Errorf("--max-size %s: exit %d, stdout %q, stderr %q", bad, r.code, r.stdout, r.stderr)
		}
	}
}

// TestBundleAnalyzeUsage covers argument and flag errors: exit 2, nothing on stdout.
func TestBundleAnalyzeUsage(t *testing.T) {
	for _, args := range [][]string{
		{"bundle", "analyze"},
		{"bundle", "analyze", "a", "b"},
		{"bundle", "analyze", "x.tar.gz", "-o", "table"},
		{"bundle", "analyze", filepath.Join(t.TempDir(), "missing.tar.gz")},
	} {
		var out, errb bytes.Buffer
		root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
		if code := apptest.Run(root, args...); code != 2 || out.Len() != 0 || errb.Len() == 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), errb.String())
		}
	}

	// The command reads no cluster, so a cluster flag is refused, not ignored, even on a readable archive.
	ok := filepath.Join(t.TempDir(), "clean.tar.gz")
	if err := os.WriteFile(ok, conformance(t, "writer/clean"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, flag := range [][]string{
		{"-n", "default"}, {"--namespace", "default"}, {"--kubeconfig", "kc"}, {"--context", "c"}, {"-A"},
		{"--request-timeout", "1s"}, {"--install", "a/b"}, {"--all-controllers"},
	} {
		for _, args := range [][]string{
			append([]string{"bundle", "analyze", ok}, flag...),
			append(slices.Clone(flag), "bundle", "analyze", ok),
		} {
			var out, errb bytes.Buffer
			root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
			name := strings.TrimLeft(flag[0], "-")
			if code := apptest.Run(root, args...); code != 2 || out.Len() != 0 || !strings.Contains(errb.String(), "reads no cluster") {
				t.Errorf("%v (%s): exit %d, stdout %d bytes, stderr %q", args, name, code, out.Len(), errb.String())
			}
		}
	}
}

// TestBundleAnalyzeHelp: help does not offer the cluster flags analyze refuses,
// and other commands still show them.
func TestBundleAnalyzeHelp(t *testing.T) {
	var out, errb bytes.Buffer
	root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
	if code := apptest.Run(root, "bundle", "analyze", "--help"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	help := out.String()
	for _, f := range []string{"--max-size", "--output", "reads no cluster"} {
		if !strings.Contains(help, f) {
			t.Errorf("help lacks %q:\n%s", f, help)
		}
	}
	for _, f := range []string{"--kubeconfig", "--context", "--namespace", "--all-namespaces", "--request-timeout", "--install", "--all-controllers"} {
		if strings.Contains(help, f) {
			t.Errorf("help offers %s:\n%s", f, help)
		}
	}
	// Hiding them for analyze does not hide them elsewhere in the same process.
	out.Reset()
	if code := apptest.Run(root, "get", "--help"); code != 0 || !strings.Contains(out.String(), "--kubeconfig") {
		t.Errorf("get --help: exit %d, lacks --kubeconfig:\n%s", code, out.String())
	}
}

// TestBundleAnalyzeHelpEmbedder keeps a help function an embedder sets on the
// root, with the refused cluster flags hidden while it runs.
func TestBundleAnalyzeHelpEmbedder(t *testing.T) {
	var out, errb bytes.Buffer
	root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
	root.SetHelpFunc(func(c *cobra.Command, _ []string) {
		f := c.InheritedFlags().Lookup("kubeconfig")
		fmt.Fprintf(c.OutOrStdout(), "custom help for %s, kubeconfig hidden=%t", c.Name(), f != nil && f.Hidden)
	})
	if code := apptest.Run(root, "bundle", "analyze", "--help"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if got, want := out.String(), "custom help for analyze, kubeconfig hidden=true"; got != want {
		t.Errorf("help %q, want %q", got, want)
	}
}

// TestRequiredCollectorsAreBuiltIn pins the collectors coverage requires to
// the built-in ones bundle runs, so a format 1 bundle of this build has them all.
func TestRequiredCollectorsAreBuiltIn(t *testing.T) {
	var out, errb bytes.Buffer
	root := app.NewRoot(app.Config{Build: apptest.TestBuild, Out: &out, Err: &errb, Now: apptest.TestNow})
	if code := apptest.Run(root, "bundle", "--list-collectors"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if got := strings.Fields(out.String()); !slices.Equal(got, bundleview.RequiredCollectors) {
		t.Errorf("built-in collectors %v, coverage requires %v", got, bundleview.RequiredCollectors)
	}
}

// TestBundleAnalyzeStdin reads the same archive from a path and from stdin.
func TestBundleAnalyzeStdin(t *testing.T) {
	for _, name := range []string{"writer/clean", "writer/rejected-listener", "writer/v0.1.1"} {
		archive := conformance(t, name)
		for _, format := range []string{"text", "json"} {
			path, stdin := analyze(t, archive, false, "-o", format), analyze(t, archive, true, "-o", format)
			if path != stdin {
				t.Errorf("%s -o %s: path and stdin differ:\n%+v\n%+v", name, format, path, stdin)
			}
		}
	}
}

// TestBundleAnalyzeNoKubeconfig runs with an unreadable KUBECONFIG: analyze
// never loads it (design §3.1).
func TestBundleAnalyzeNoKubeconfig(t *testing.T) {
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte("not: [a kubeconfig"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kc)
	// The same environment fails a command that loads the kubeconfig.
	var out, errb bytes.Buffer
	if code := apptest.Run(app.NewRoot(app.Config{Out: &out, Err: &errb}), "get", "gateways"); code == 0 {
		t.Fatalf("get with an unreadable KUBECONFIG: exit 0, want an error")
	}
	r := analyze(t, conformance(t, "writer/clean"), true, "-o", "json")
	if r.code != 0 || r.stderr != "" {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	if e := decodeAnalysis(t, r.stdout); e.SchemaVersion != "kgwctl.kgateway.dev/v1alpha2" || e.Kind != "BundleAnalysis" {
		t.Errorf("envelope %s %s", e.SchemaVersion, e.Kind)
	}
}

// goldenFixtures are the conformance fixtures with goldens, by path below
// testdata/conformance.
func goldenFixtures(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{"writer", "reader", "payload"} {
		names, err := filepath.Glob(filepath.Join(conformanceDir(t), dir, "*.tar.gz"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			out = append(out, dir+"/"+strings.TrimSuffix(filepath.Base(n), ".tar.gz"))
		}
	}
	return out
}

// bigFixtures are the fixtures whose JSON goldens would be megabytes, with
// their count of coverage items (records that are not evidence).
var bigFixtures = map[string]int{"bounded-manifest": 3596, "cut-manifest": 4096}

// TestBundleAnalyzeGoldens pins text, JSON and YAML on the conformance
// fixtures. Goldens are reviewed, not just regenerated.
func TestBundleAnalyzeGoldens(t *testing.T) {
	fixtures := goldenFixtures(t)
	if len(fixtures) < 29 {
		t.Fatalf("only %d conformance fixtures", len(fixtures))
	}
	for _, rel := range fixtures {
		name := strings.ReplaceAll(strings.TrimPrefix(rel, "writer/"), "/", "-")
		archive := conformance(t, rel)
		t.Run(name, func(t *testing.T) {
			formats := []string{"text", "json", "yaml"}
			if items, big := bigFixtures[name]; big {
				// Thousands of item rows: the text golden caps them, JSON is checked by count.
				formats = formats[:1]
				var e struct {
					Item struct {
						Coverage struct {
							Items []json.RawMessage `json:"items"`
						} `json:"coverage"`
					} `json:"item"`
				}
				if err := json.Unmarshal([]byte(analyze(t, archive, false, "-o", "json").stdout), &e); err != nil {
					t.Fatal(err)
				}
				if len(e.Item.Coverage.Items) != items {
					t.Errorf("coverage items = %d, want %d", len(e.Item.Coverage.Items), items)
				}
			}
			for _, format := range formats {
				r := analyze(t, archive, false, "-o", format)
				apptest.Golden(t, "bundle-analyze", name+"."+format, normalizeSnellius(t, format, r.stdout))
			}
		})
	}
	// A recorded report with findings: no fixture carries one.
	recorded := repack(t, "writer/clean", withCheckReport(findingsReport(true)))
	for _, format := range []string{"text", "json"} {
		apptest.Golden(t, "bundle-analyze", "recorded-findings."+format, normalizeSnellius(t, format, analyze(t, recorded, false, "-o", format).stdout))
	}
	// The writer-produced offline fixtures: cleared, replaced, downstream and older writers.
	for _, name := range offlineFixtures {
		archive := storedFixture(t, name)
		t.Run("offline-"+name, func(t *testing.T) {
			for _, format := range []string{"text", "json", "yaml"} {
				apptest.Golden(t, "bundle-analyze", "offline-"+name+"."+format, normalizeSnellius(t, format, analyze(t, archive, false, "-o", format).stdout))
			}
		})
	}
}

// offlineFixtures are the archives under testdata/offline/writer.
var offlineFixtures = []string{"check-005-cleared", "check-005-replaced", "check-021-controller", "check-021-downstream",
	"v0.1.1-controller-down", "v0.2.0-controller-down", "v0.2.0-projected-token"}

// snelliusVersion matches recomputed.snellius in each format; the recorded
// producer's version is archive content and stays as written.
var snelliusVersion = map[string]*regexp.Regexp{
	"json": regexp.MustCompile(`("recomputed": \{\n\s+"ran": true,\n\s+"snellius": )"[^"]*"`),
	"yaml": regexp.MustCompile(`(?m)^(    snellius: )\S+$`),
	"text": regexp.MustCompile(`(?m)^(  Snellius )\S+( · now )`),
}

// normalizeSnellius replaces the recomputing Snellius version, so a Snellius
// bump changes no golden; TestRecomputedSnelliusVersion pins the real value.
func normalizeSnellius(t *testing.T, format, out string) string {
	t.Helper()
	re := snelliusVersion[format]
	if n := len(re.FindAllStringIndex(out, -1)); n > 1 {
		t.Fatalf("-o %s: %d recomputed Snellius versions, want at most 1", format, n)
	}
	repl := "${1}SNELLIUS${2}"
	if format == "json" {
		repl = `${1}"SNELLIUS"`
	}
	return re.ReplaceAllString(out, repl)
}

// TestRecomputedSnelliusVersion: recomputed.snellius, normalized in the
// goldens, is offline.Version() in every format, and a built kgwctl reports
// the Snellius version from go.mod. Test binaries of some Go releases carry
// no dependency versions, so offline.Version() alone may read "dev" here.
func TestRecomputedSnelliusVersion(t *testing.T) {
	want := offline.Version()
	if want == "" {
		t.Fatal("offline.Version() is empty")
	}
	archive := conformance(t, "writer/clean")
	t.Run("built binary", func(t *testing.T) { builtSnelliusVersion(t, archive) })
	var e struct {
		Item struct {
			Recomputed struct {
				Snellius string `json:"snellius"`
			} `json:"recomputed"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(analyze(t, archive, false, "-o", "json").stdout), &e); err != nil {
		t.Fatal(err)
	}
	if e.Item.Recomputed.Snellius != want {
		t.Errorf("json recomputed.snellius = %q, want %q", e.Item.Recomputed.Snellius, want)
	}
	for format, line := range map[string]string{"yaml": "\n    snellius: " + want + "\n", "text": "\n  Snellius " + want + " · now "} {
		out := analyze(t, archive, false, "-o", format).stdout
		if !strings.Contains(out, line) {
			t.Errorf("-o %s lacks %q", format, line)
		}
		if normalizeSnellius(t, format, out) == out {
			t.Errorf("-o %s: normalization changed nothing", format)
		}
	}
}

// builtSnelliusVersion builds cmd/kgwctl and checks that bundle analyze on
// archive reports the Snellius version that go.mod requires.
func builtSnelliusVersion(t *testing.T, archive []byte) {
	mod, err := exec.Command("go", "list", "-m", "-f", "{{.Version}}", "github.com/DuncanDoyle/snellius").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	want := strings.TrimSpace(string(mod))
	bin := filepath.Join(t.TempDir(), "kgwctl")
	build := exec.Command("go", "build", "-o", bin, "./cmd/kgwctl")
	build.Dir = filepath.Join("..", "..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	run := exec.Command(bin, "bundle", "analyze", "-", "-o", "json")
	run.Stdin = bytes.NewReader(archive)
	out, _ := run.Output() // a nonzero exit is expected: the archive has gaps
	var e struct {
		Item struct {
			Recomputed struct {
				Snellius string `json:"snellius"`
			} `json:"recomputed"`
		} `json:"item"`
	}
	if err := json.Unmarshal(out, &e); err != nil {
		t.Fatalf("decode analyze output: %v", err)
	}
	if e.Item.Recomputed.Snellius != want {
		t.Errorf("built kgwctl reports Snellius %q, want %q from go.mod", e.Item.Recomputed.Snellius, want)
	}
}
