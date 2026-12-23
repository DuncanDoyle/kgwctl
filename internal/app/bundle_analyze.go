package app

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
	"github.com/DuncanDoyle/kgwctl/internal/print"
)

// defaultAnalyzeMaxSize caps the uncompressed archive bundle analyze reads (design §3.1).
const defaultAnalyzeMaxSize = "1Gi"

// clusterFlags are the global flags that select or reach a cluster.
var clusterFlags = []string{flagKubeconfig, flagContext, flagNamespace, flagAllNamespaces, flagRequestTimeout,
	flagInstall, flagAllControllers}

// newBundleAnalyzeCmd builds bundle analyze (phase 4c design §3, §6). It reads
// the archive offline: no kubeconfig and no Kubernetes API request. The
// offline recompute uses Snellius's stock registry, never the build's (§15.2a).
func newBundleAnalyzeCmd(hooks bundleTestHooks) *cobra.Command {
	var output, maxSize string
	cmd := &cobra.Command{
		Use:   "analyze <archive>|-",
		Short: "Analyze a support bundle offline: coverage, recorded findings and proxy listeners",
		Long: "Analyze a support bundle offline: coverage, recorded findings and proxy listeners.\n\n" +
			"It reads no cluster and needs no kubeconfig, so the global cluster flags are refused.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErr(fmt.Errorf("analyze takes one archive path or -, got %d\nUsage: %s", len(args), cmd.UseLine()))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, name := range clusterFlags {
				if cmd.Flags().Changed(name) {
					return usageErr(fmt.Errorf("--%s is not allowed: bundle analyze reads no cluster", name))
				}
			}
			if output != print.FormatText && output != print.FormatJSON && output != print.FormatYAML {
				return usageErr(fmt.Errorf("invalid --output %q: want text, json or yaml", output))
			}
			q, err := resource.ParseQuantity(maxSize)
			if err != nil || q.Value() <= 0 {
				return usageErr(fmt.Errorf("invalid --max-size %q: want a positive size such as 1Gi", maxSize))
			}
			in := cmd.InOrStdin()
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return usageErr(fmt.Errorf("open archive: %w", err))
				}
				defer f.Close()
				in = f
			}
			b, err := kgwbundle.Read(in, kgwbundle.ReadOptions{MaxTotal: q.Value()})
			if err != nil {
				// R2 and R3: no envelope, the reason on stderr.
				return &ExitError{Code: 2, Err: readError(err)}
			}
			a := bundleview.New(b, bundleview.WithContext(cmd.Context()), bundleview.WithRunner(hooks.OfflineRun))
			if hooks.Analyzed != nil {
				hooks.Analyzed(a)
			}
			if err := writeAnalysis(cmd.OutOrStdout(), output, a); err != nil {
				return &ExitError{Code: 2, Err: err}
			}
			switch code := a.ExitCode(); code {
			case 0:
				return nil
			case 2:
				return &ExitError{Code: 2, Err: fmt.Errorf("bundle coverage is incomplete: %d %s", len(a.Coverage.Gaps), plural(len(a.Coverage.Gaps), "gap", "gaps"))}
			default:
				return &ExitError{Code: code}
			}
		},
	}
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &ExitError{Code: 2, Err: fmt.Errorf("%w\nUsage: %s", err, c.UseLine())}
	})
	fs := cmd.Flags()
	fs.StringVarP(&output, "output", "o", print.FormatText, "Output format: text, json or yaml")
	fs.StringVar(&maxSize, "max-size", defaultAnalyzeMaxSize, "Cap on the uncompressed archive size")
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		// Resolve the help function at call time, so an embedder's root SetHelpFunc still applies.
		help := (&cobra.Command{}).HelpFunc()
		if p := c.Parent(); p != nil {
			help = p.HelpFunc()
		}
		// The refused cluster flags are hidden for this help only; they are the root's, shared by every command.
		var hidden []*pflag.Flag
		for _, name := range clusterFlags {
			if f := c.InheritedFlags().Lookup(name); f != nil && !f.Hidden {
				f.Hidden = true
				hidden = append(hidden, f)
			}
		}
		defer func() {
			for _, f := range hidden {
				f.Hidden = false
			}
		}()
		help(c, args)
	})
	return cmd
}

// readError words a refused archive for stderr; archive text is made terminal-safe.
func readError(err error) error {
	var tn *kgwbundle.FormatTooNewError
	if errors.As(err, &tn) {
		return fmt.Errorf("bundle format %d is newer than this kgwctl supports", tn.Version)
	}
	return fmt.Errorf("read bundle: %s", print.Clean(err.Error()))
}

// writeAnalysis prints a as text or as one BundleAnalysis envelope.
func writeAnalysis(w io.Writer, output string, a bundleview.Analysis) error {
	if output == print.FormatText {
		return print.BundleAnalysisText(w, a)
	}
	return print.Envelope(w, output, "BundleAnalysis", a)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
