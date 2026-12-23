package bundleview

import "testing"

// TestExitCode applies design §3.3 rows 2 to 4: a finding is 1, even with a
// gap; else a gap is 2; else 0.
func TestExitCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
	}{
		{"writer/clean", 0},
		{"writer/proxy-list-empty", 0},
		{"writer/rejected-listener", 1},
		{"writer/listener-error-state", 1},
		// A listener finding beside a skipped entry, which is a replica gap.
		{"writer/listener-malformed-and-error-state", 1},
		{"writer/reader-role-only", 2},
		{"writer/listener-section-missing", 2},
		{"writer/v0.1.1", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := New(readConformance(t, tc.name)).ExitCode(); got != tc.want {
				t.Errorf("exit = %d, want %d", got, tc.want)
			}
		})
	}
	// An info finding does not count; handMade has the capture end the offline run needs.
	info := report(install(`{"error":0,"warning":0,"info":1}`, finding("info")))
	if got := New(handMade(t, info)).ExitCode(); got != 0 {
		t.Errorf("info only: exit = %d, want 0", got)
	}
}

// TestNewDecodesRecordedOnce: the recorded report, which can be large, is
// decoded once per analysis and shared by coverage and the recorded view.
func TestNewDecodesRecordedOnce(t *testing.T) {
	b := readConformance(t, "writer/clean")
	before := recordedDecodes.Load()
	New(b)
	if n := recordedDecodes.Load() - before; n != 1 {
		t.Errorf("decodes = %d, want 1", n)
	}
}
