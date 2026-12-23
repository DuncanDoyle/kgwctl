package cli_test

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/snellius/pkg/extension"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/testenv"
	"github.com/DuncanDoyle/kgwctl/pkg/cli"
)

// TestBundleWithoutBuildInfo: a root built without WithBuildInfo records the
// kgwctl version as "unknown", so the format module reads the report as usable.
// The report records the test binary's main module, and registry "custom"
// only when the root was built with WithRegistry.
func TestBundleWithoutBuildInfo(t *testing.T) {
	env := testenv.New(t, testenv.Options{Fixtures: []string{"../../internal/testenv/testdata/healthy.yaml"}})
	_, names, _ := listCollectors(t)
	var skip []string
	for _, n := range strings.Fields(names) {
		if n != "check" {
			skip = append(skip, n)
		}
	}
	if !slices.Contains(skip, "api") {
		t.Errorf("collectors %v lack api", skip)
	}
	wantModule := kgwbundle.Unknown
	if info, ok := debug.ReadBuildInfo(); ok {
		wantModule = cmp.Or(info.Main.Path, kgwbundle.Unknown)
	}
	for _, tc := range []struct {
		name         string
		opts         []cli.Option
		wantRegistry string
	}{
		{"default registry", nil, kgwbundle.RegistryStock},
		{"WithRegistry", []cli.Option{cli.WithRegistry(extension.New())}, kgwbundle.RegistryCustom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "b.tar.gz")
			root := cli.NewRootCommand(tc.opts...)
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs([]string{"--kubeconfig", env.Kubeconfig, "bundle", "-o", out, "--skip", strings.Join(skip, ",")})
			_ = cli.Execute(root)
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("no archive: %v; stderr %q", err, stderr.String())
			}
			b, err := kgwbundle.Read(bytes.NewReader(data), kgwbundle.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			p, ev, reason := kgwbundle.DecodeCheckProducer(b)
			if reason != "" || !ev.Usable || p == nil || p.Kgwctl != "unknown" || p.Snellius == "" {
				t.Fatalf("producer %+v, reason %q, err %v; want usable with kgwctl unknown", p, reason, ev.Err)
			}
			if p.Module != wantModule || p.Registry != tc.wantRegistry {
				t.Errorf("producer %+v, want module %q and registry %q", p, wantModule, tc.wantRegistry)
			}
		})
	}
}
