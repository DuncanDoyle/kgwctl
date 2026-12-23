// Package apptest holds the helpers that the tests of package app and its
// command test packages share: running the root command, envtest setup and goldens.
package apptest

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/DuncanDoyle/kgwctl/internal/app"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// moduleRoot is the directory of go.mod above the test's working directory.
var moduleRoot = func() string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("apptest: no go.mod above the working directory")
		}
		dir = parent
	}
}()

// Fixture paths, absolute so that every test package resolves them alike.
var (
	HealthyFixture   = filepath.Join(moduleRoot, "internal/testenv/testdata/healthy.yaml")
	TwoInstalls      = filepath.Join(moduleRoot, "internal/testenv/testdata/two-installs.yaml")
	xListenerSetCRDs = filepath.Join(moduleRoot, "internal/testenv/testdata/crds/xlistenerset")
)

// Resource names as kubectl spells them.
const (
	CRDsResource = "customresourcedefinitions.apiextensions.k8s.io"
	HTTPRoutes   = "httproutes.gateway.networking.k8s.io"
)

// TestBuild is the build info every test root reports.
var TestBuild = app.BuildInfo{Version: "v0.1.0", Commit: "a1b2c3d", GoVersion: "go1.26.0"}

// TestNow puts AGE ten days after creation, so every fixture object prints "10d".
func TestNow() time.Time { return time.Now().Add(240 * time.Hour) }

// Result is one command run.
type Result struct {
	Code           int
	Stdout, Stderr string
	Took           time.Duration
}

// Run executes root with args and returns its exit code.
func Run(root *cobra.Command, args ...string) int {
	root.SetArgs(args)
	return app.Execute(root)
}

// NewEnv starts an Env with the XListenerSet CRD, so served kinds never depend on test order (R18).
func NewEnv(t *testing.T, opts testenv.Options) *testenv.Env {
	t.Helper()
	opts.CRDDirs = append(opts.CRDDirs, xListenerSetCRDs)
	return testenv.New(t, opts)
}

// Golden compares got with testdata/<dir>/<name>.golden, or rewrites it with -update.
func Golden(t *testing.T, dir, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", dir, name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if want := ReadGolden(t, dir, name); got != want {
		t.Errorf("output differs from %s\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// ReadGolden returns testdata/<dir>/<name>.golden.
func ReadGolden(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", dir, name+".golden"))
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	return string(b)
}

// SyncBuffer is a bytes.Buffer safe for one writer and a concurrent reader.
type SyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *SyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *SyncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
