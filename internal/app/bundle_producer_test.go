package app

import (
	"runtime/debug"
	"testing"
)

// TestSnelliusVersion: the module version comes from the build info; a replace
// with a version wins, and a directory replace, a missing module or no build
// info reads "unknown".
func TestSnelliusVersion(t *testing.T) {
	info := func(deps ...*debug.Module) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Deps: deps}, true }
	}
	tests := []struct {
		name string
		read func() (*debug.BuildInfo, bool)
		want string
	}{
		{"listed", info(&debug.Module{Path: snelliusModule, Version: "v0.9.0"}), "v0.9.0"},
		{"replaced by a version", info(&debug.Module{Path: snelliusModule, Version: "v0.9.0", Replace: &debug.Module{Path: "example.test/fork", Version: "v1.2.3"}}), "v1.2.3"},
		{"replaced by a directory", info(&debug.Module{Path: snelliusModule, Version: "v0.9.0", Replace: &debug.Module{Path: "../snellius"}}), "unknown"},
		{"absent", info(&debug.Module{Path: "example.test/other", Version: "v1.0.0"}), "unknown"},
		{"no build info", func() (*debug.BuildInfo, bool) { return nil, false }, "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := snelliusVersion(tc.read); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMainModule: the module comes from the build info's main module; a
// build without one, or without build info, reads "unknown".
func TestMainModule(t *testing.T) {
	info := func(path string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Path: path}}, true }
	}
	tests := []struct {
		name string
		read func() (*debug.BuildInfo, bool)
		want string
	}{
		{"kgwctl", info("github.com/DuncanDoyle/kgwctl"), "github.com/DuncanDoyle/kgwctl"},
		{"downstream main", info("example.test/vendorctl"), "example.test/vendorctl"},
		{"no main module", info(""), "unknown"},
		{"no build info", func() (*debug.BuildInfo, bool) { return nil, false }, "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mainModule(tc.read); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
