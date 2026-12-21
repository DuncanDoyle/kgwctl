package bundleview

import (
	"fmt"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
)

// peakBudget guards the recorded-report path: a report at the shared JSON
// limits must analyze within it (measured, not proven). It sits under the
// 512 MiB budget of the whole command (design §15.8, D-044).
const peakBudget = 448 << 20

// heapNow reads the bytes of live and unswept heap objects.
func heapNow() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// peakHeap runs fn and returns the highest heap seen while it ran, less the
// heap before it, as the module's memory guard measures it.
func peakHeap(fn func() any) uint64 {
	runtime.GC()
	base := heapNow()
	var stop atomic.Bool
	started := make(chan struct{})
	var sampled uint64
	var wg sync.WaitGroup
	wg.Go(func() {
		sampled = heapNow()
		close(started)
		for !stop.Load() {
			sampled = max(sampled, heapNow())
			time.Sleep(20 * time.Microsecond)
		}
	})
	<-started
	result := fn()
	end := heapNow()
	runtime.KeepAlive(result)
	stop.Store(true)
	wg.Wait()
	return max(sampled, end, base) - base
}

// repeated is n copies of item joined by commas.
func repeated(item string, n int) string {
	return strings.TrimSuffix(strings.Repeat(item+",", n), ",")
}

// recordedShapes are check reports near the shared JSON limits: the most
// nodes in each part of the report, and the most bytes. Each is built when
// measured, so only that input is resident.
func recordedShapes() map[string]func() string {
	n := int(kgwbundle.DefaultJSONLimits.MaxNodes) - 64 // room for the envelope
	size := int(kgwbundle.DefaultJSONLimits.MaxBytes) - 1024
	installs := func(counts, findings string) string {
		return `{"counts":` + counts + `,"findings":[` + findings + `]}`
	}
	info := func(k int) string { return fmt.Sprintf(`{"error":0,"warning":0,"info":%d}`, k) }
	const at = `"2026-01-02T03:04:05Z"`
	return map[string]func() string{
		"findings": func() string {
			k := n / 5
			return report(installs(info(k), repeated(`{"id":"f","severity":"info"}`, k)))
		},
		"installs": func() string {
			return report(repeated(installs(info(0), ""), n/11))
		},
		"checks": func() string {
			k := n / 5
			return report(`{"counts":` + info(0) + `,"findings":[],"checks":[` + repeated(`{"name":"x","ok":true}`, k) + `]}`)
		},
		"observed": func() string {
			k := n / 10
			return checkEnv(`{"installs":[],"observation":{"startedAt":` + at + `,"endedAt":` + at + `,"observed":[` +
				repeated(`{"id":"a","severities":[{"severity":"info","at":`+at+`}]}`, k) + `]}}`)
		},
		"evidence": func() string {
			k := n / 10
			return report(installs(info(k), repeated(`{"id":"f","severity":"info","evidence":{"a":[1]}}`, k)))
		},
		"long message": func() string {
			return report(installs(info(1), `{"id":"f","severity":"info","message":"`+strings.Repeat("a", size-200)+`"}`))
		},
		"findings, long messages": func() string {
			k := n / 7
			pad := strings.Repeat("a", (size-k*50)/k)
			return report(installs(info(k), repeated(`{"id":"f","severity":"info","message":"`+pad+`"}`, k)))
		},
	}
}

// TestRecordedMemory analyzes each shape through New with only that bundle
// resident, and logs its sampled peak heap above the baseline. Each must stay
// within peakBudget: a measurement of these shapes, not a proof for every input.
func TestRecordedMemory(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("measures heap at the node budget; the race detector inflates it")
	}
	for name, build := range recordedShapes() {
		rep := build()
		b := withCheck(t, rep)
		var a Analysis
		peak := peakHeap(func() any {
			a = New(b)
			return a
		})
		t.Logf("%-24s %9d bytes  peak %4d MiB", name, len(rep), peak>>20)
		// A report the limits refuse would measure nothing.
		if !a.Recorded.Usable {
			t.Errorf("%s: unusable: %s", name, a.Recorded.Error)
		}
		if peak > peakBudget {
			t.Errorf("%s: peak heap %d MiB, bound %d MiB", name, peak>>20, peakBudget>>20)
		}
	}
}
