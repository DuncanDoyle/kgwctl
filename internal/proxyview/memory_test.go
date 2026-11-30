package proxyview_test

import (
	"bytes"
	"encoding/json"
	"runtime"
	"runtime/metrics"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/model"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/parser"
)

// peakHeap runs fn and returns the highest heap object bytes sampled while it
// ran, less the heap before it, so data fn reads counts as already resident.
func peakHeap(fn func()) uint64 {
	const metric = "/memory/classes/heap/objects:bytes"
	runtime.GC()
	s := []metrics.Sample{{Name: metric}}
	metrics.Read(s)
	base := s[0].Value.Uint64()
	var peak atomic.Uint64
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Go(func() {
		s := []metrics.Sample{{Name: metric}}
		for !stop.Load() {
			metrics.Read(s)
			if v := s[0].Value.Uint64(); v > peak.Load() {
				peak.Store(v)
			}
			time.Sleep(20 * time.Microsecond)
		}
	})
	fn()
	stop.Store(true)
	wg.Wait()
	return max(peak.Load(), base) - base
}

// largeDump grows the recorded demo dump to about size bytes: copies of its
// dynamic listeners, route configurations and clusters, each copy renamed so
// listeners, routes and clusters still join by name. It also returns the
// entries added per list field.
func largeDump(t *testing.T, size int) ([]byte, map[string]int) {
	t.Helper()
	var dump struct {
		Configs []map[string]json.RawMessage `json:"configs"`
	}
	// Compact first: the grown dump is written compact, so sizes add up.
	var demo bytes.Buffer
	if err := json.Compact(&demo, golden(t, "demo.json")); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(demo.Bytes(), &dump); err != nil {
		t.Fatal(err)
	}
	lists := map[string]string{
		"type.googleapis.com/envoy.admin.v3.ListenersConfigDump": "dynamic_listeners",
		"type.googleapis.com/envoy.admin.v3.RoutesConfigDump":    "dynamic_route_configs",
		"type.googleapis.com/envoy.admin.v3.ClustersConfigDump":  "dynamic_active_clusters",
	}
	// names are the quoted names a copy renames: listener, route configuration and cluster names.
	var names [][]byte
	type entry struct {
		Name        string `json:"name"`
		RouteConfig struct {
			Name string `json:"name"`
		} `json:"route_config"`
		Cluster struct {
			Name string `json:"name"`
		} `json:"cluster"`
	}
	originals, fields, entries := map[int][]byte{}, map[int]string{}, map[int]int{}
	base := demo.Len()
	for i, c := range dump.Configs {
		var typ string
		_ = json.Unmarshal(c["@type"], &typ)
		field, ok := lists[typ]
		if !ok {
			continue
		}
		fields[i] = field
		raw := bytes.TrimSpace(c[field])
		originals[i] = raw[1 : len(raw)-1] // the list without its brackets
		var es []entry
		if err := json.Unmarshal(raw, &es); err != nil {
			t.Fatal(err)
		}
		entries[i] = len(es)
		for _, e := range es {
			for _, n := range []string{e.Name, e.RouteConfig.Name, e.Cluster.Name} {
				if n != "" {
					names = append(names, []byte(strconv.Quote(n)))
				}
			}
		}
	}
	grown, added := map[int]*bytes.Buffer{}, map[string]int{}
	for i, o := range originals {
		grown[i] = bytes.NewBuffer(append([]byte{}, o...))
	}
	for n, total := 0, base; total < size; n++ {
		suffix := "-" + strconv.Itoa(n)
		for i, o := range originals {
			cp := o
			for _, name := range names {
				cp = bytes.ReplaceAll(cp, name, append(append(name[:len(name)-1:len(name)-1], suffix...), '"'))
			}
			if total+len(cp)+1 > size {
				total = size
				break
			}
			grown[i].WriteByte(',')
			grown[i].Write(cp)
			total += len(cp) + 1
			added[fields[i]] += entries[i]
		}
	}
	for i, b := range grown {
		dump.Configs[i][fields[i]] = json.RawMessage("[" + b.String() + "]")
	}
	out, err := json.Marshal(dump)
	if err != nil {
		t.Fatal(err)
	}
	return out, added
}

// TestLargeDumpMemory measures the peak heap of a 64Mi config dump, grown
// from a recorded one, through the xdsview parse that kgwctl uses. The dump
// must pass the shared dump pre-check, the parse must decode every listener
// and route configuration it holds, and stay under 1Gi.
func TestLargeDumpMemory(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("parses a 64Mi dump; the race detector distorts heap measurements")
	}
	// demo.json holds 2 static and 1 dynamic listener, and 5 route configurations:
	// 2 static, 1 dynamic and 2 inline in the static listeners.
	const demoListeners, demoRouteConfigs = 3, 5
	body, added := largeDump(t, kgwbundle.MaxPayloadSize)
	if err := kgwbundle.ScanJSON(body, kgwbundle.DefaultDumpLimits); err != nil {
		t.Fatalf("pre-check: %v", err)
	}
	// nodes is the dump's node count as the pre-check counts it.
	lo, hi := int64(0), int64(1)<<32
	for lo < hi {
		mid := (lo + hi) / 2
		if kgwbundle.ScanJSON(body, kgwbundle.DecodeLimits{MaxDepth: 1 << 20, MaxNodes: mid, MaxBytes: 1 << 30}) == nil {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	var snap *model.Snapshot
	var err error
	start := time.Now()
	peak := peakHeap(func() {
		snap, err = parser.Parse(bytes.NewReader(body), parser.Options{})
		runtime.KeepAlive(snap)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d bytes, %d nodes (%.1f per KiB), %d listeners, %d route configurations: parse %v, peak heap %d MiB",
		len(body), lo, float64(lo)*1024/float64(len(body)), len(snap.Listeners), len(snap.RouteConfigs), time.Since(start).Round(time.Millisecond), peak>>20)
	// A parser that skipped a section would return a cheaper snapshot without an error.
	wantL, wantR := demoListeners+added["dynamic_listeners"], demoRouteConfigs+added["dynamic_route_configs"]
	if len(snap.Listeners) != wantL || len(snap.RouteConfigs) != wantR || added["dynamic_listeners"] == 0 || added["dynamic_route_configs"] == 0 {
		t.Errorf("decoded %d listeners and %d route configurations, want %d and %d", len(snap.Listeners), len(snap.RouteConfigs), wantL, wantR)
	}
	if peak > 1<<30 {
		t.Errorf("peak heap %d MiB, over 1Gi", peak>>20)
	}
}
