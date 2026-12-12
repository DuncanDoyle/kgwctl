// Package app builds the root command and runs it (design §3, §8).
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/DuncanDoyle/snellius/pkg/extension"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/provenance"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/DuncanDoyle/kgwbundle"
	"github.com/DuncanDoyle/kgwctl/internal/quiet"
	"github.com/DuncanDoyle/kgwctl/internal/view"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// BuildInfo identifies the build.
type BuildInfo = view.BuildInfo

// Config configures NewRoot.
type Config struct {
	// Name is the binary name in help and completions.
	Name string
	// Registry holds the kinds, detectors and checks; nil means extension.New().
	Registry *extension.Registry
	// CustomRegistry marks Registry as a downstream build's own; the bundle's
	// check report then records registry "custom", else "stock".
	CustomRegistry bool
	// Commands are added as top-level commands.
	Commands []*cobra.Command
	// Collectors are downstream bundle collectors, run after the built-in ones.
	Collectors []pb.Collector
	// Modules are the provenance modules proxy routes composes; nil means proxyview.DefaultModules().
	Modules []provenance.Module
	Build   BuildInfo
	// Out and Err default to os.Stdout and os.Stderr.
	Out, Err io.Writer
	// Now is the clock AGE is measured against; nil means time.Now.
	Now func() time.Time
}

// Flags are the global cluster flags (design §6.1).
type Flags struct {
	Kubeconfig     string
	ContextName    string
	Namespace      string
	AllNamespaces  bool
	RequestTimeout time.Duration
	Install        string
	AllControllers bool
}

// Flag names, shared by Bind and FlagsFrom.
const (
	flagKubeconfig     = "kubeconfig"
	flagContext        = "context"
	flagNamespace      = "namespace"
	flagAllNamespaces  = "all-namespaces"
	flagRequestTimeout = "request-timeout"
	flagInstall        = "install"
	flagAllControllers = "all-controllers"
)

// DefaultRequestTimeout is the default of --request-timeout.
const DefaultRequestTimeout = 30 * time.Second

// Bind registers the global flags on fs.
func (f *Flags) Bind(fs *pflag.FlagSet) {
	fs.StringVar(&f.Kubeconfig, flagKubeconfig, "", "Path to the kubeconfig file")
	fs.StringVar(&f.ContextName, flagContext, "", "Kubeconfig context to use")
	fs.StringVarP(&f.Namespace, flagNamespace, "n", "", "Namespace scope; defaults to the context's namespace")
	fs.BoolVarP(&f.AllNamespaces, flagAllNamespaces, "A", false, "List across all namespaces")
	fs.DurationVar(&f.RequestTimeout, flagRequestTimeout, DefaultRequestTimeout, "Deadline for all cluster I/O of the command")
	fs.StringVar(&f.Install, flagInstall, "", "Select the install `<ns>/<name>`")
	fs.BoolVar(&f.AllControllers, flagAllControllers, false, "Show objects of all controllers, not only the selected install's")
}

// FlagsFrom reads the global flags as parsed for cmd or one of its parents.
// It fails if they are not registered (cmd is outside NewRoot) or if
// --request-timeout is negative.
func FlagsFrom(cmd *cobra.Command) (*Flags, error) {
	fs := cmd.Flags()
	f := &Flags{}
	var errs []error
	get := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	var err error
	f.Kubeconfig, err = fs.GetString(flagKubeconfig)
	get(err)
	f.ContextName, err = fs.GetString(flagContext)
	get(err)
	f.Namespace, err = fs.GetString(flagNamespace)
	get(err)
	f.AllNamespaces, err = fs.GetBool(flagAllNamespaces)
	get(err)
	f.RequestTimeout, err = fs.GetDuration(flagRequestTimeout)
	get(err)
	f.Install, err = fs.GetString(flagInstall)
	get(err)
	f.AllControllers, err = fs.GetBool(flagAllControllers)
	get(err)
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("global flags not registered on %q: %w", cmd.Name(), err)
	}
	if f.RequestTimeout < 0 {
		return nil, fmt.Errorf("invalid --%s %v: must not be negative", flagRequestTimeout, f.RequestTimeout)
	}
	return f, nil
}

// RESTConfig loads the kubeconfig with the standard clientcmd rules and
// returns the config and the namespace to use: -n, else the context's, and ""
// for -A.
func (f *Flags) RESTConfig() (*rest.Config, string, error) {
	cfg, err := f.clientConfig().ClientConfig()
	if err != nil {
		return nil, "", fmt.Errorf("load kubeconfig: %w", err)
	}
	ns, err := f.ContextNamespace()
	if err != nil {
		return nil, "", err
	}
	return cfg, ns, nil
}

// ContextNamespace returns the namespace RESTConfig would, without building
// a client config, so it needs no reachable cluster.
func (f *Flags) ContextNamespace() (string, error) {
	ns, _, err := f.clientConfig().Namespace()
	if err != nil {
		return "", fmt.Errorf("resolve namespace: %w", err)
	}
	if f.AllNamespaces {
		ns = ""
	}
	return ns, nil
}

// clientConfig applies the standard clientcmd rules with the global flags.
func (f *Flags) clientConfig() clientcmd.ClientConfig {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = f.Kubeconfig
	overrides := &clientcmd.ConfigOverrides{CurrentContext: f.ContextName}
	if f.Namespace != "" {
		overrides.Context.Namespace = f.Namespace
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
}

// Context returns parent bounded by --request-timeout (design §4.4); 0 means
// no deadline.
func (f *Flags) Context(parent context.Context) (context.Context, context.CancelFunc) {
	if f.RequestTimeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, f.RequestTimeout)
}

// NewRoot builds the root command with the global flags, get, describe, check,
// proxy, bundle, version, completion and cfg.Commands.
func NewRoot(cfg Config) *cobra.Command {
	return newRoot(cfg, checkTestHooks{}, proxyTestHooks{}, bundleTestHooks{})
}

func newRoot(cfg Config, hooks checkTestHooks, proxyHooks proxyTestHooks, bundleHooks bundleTestHooks) *cobra.Command {
	if cfg.Name == "" {
		cfg.Name = "kgwctl"
	}
	if cfg.Out == nil {
		cfg.Out = os.Stdout
	}
	if cfg.Err == nil {
		cfg.Err = os.Stderr
	}
	if cfg.Registry == nil {
		cfg.Registry = extension.New()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Build.Name == "" {
		cfg.Build.Name = cfg.Name
	}
	root := &cobra.Command{
		Use:           cfg.Name,
		Short:         "Inspect kgateway installs and the Gateway API objects they serve",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(cfg.Out)
	root.SetErr(cfg.Err)
	(&Flags{}).Bind(root.PersistentFlags())
	root.AddCommand(newGetCmd(cfg.Registry, cfg.Now), newDescribeCmd(cfg.Registry, cfg.Now), newVersionCmd(cfg.Registry, cfg.Build),
		newCheckCmd(cfg.Registry, cfg.Build, cfg.Now, hooks), newProxyCmd(cfg.Now, cfg.Modules, proxyHooks),
		newBundleCmd(cfg.Registry, registryKind(cfg.CustomRegistry), cfg.Build, cfg.Collectors, bundleHooks))
	root.AddCommand(cfg.Commands...)
	return root
}

// signalStopKey holds Execute's NotifyContext stop func in the command context.
type signalStopKey struct{}

// defaultOnCancel restores the default interrupt handling once ctx ends, so a
// second Ctrl-C ends the process at once. The returned func stops watching.
func defaultOnCancel(ctx context.Context) func() bool { return restoreOnCancel(ctx, nil) }

// restoreOnCancel is defaultOnCancel; done, if set, runs once the handling is restored (tests).
func restoreOnCancel(ctx context.Context, done func()) func() bool {
	stop, ok := ctx.Value(signalStopKey{}).(context.CancelFunc)
	if !ok {
		return func() bool { return false }
	}
	return context.AfterFunc(ctx, func() {
		stop()
		if done != nil {
			done()
		}
	})
}

// Execute runs root until it returns or the process is interrupted. An error
// prints as "Error: <msg>" on stderr and gives 1; an ExitError gives its code
// and prints only when it carries an error; success gives 0. It silences
// client-go's klog output once per process: commands report inputs as warnings.
func Execute(root *cobra.Command) int {
	quiet.Klog()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := root.ExecuteContext(context.WithValue(ctx, signalStopKey{}, stop))
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Err != nil {
			fmt.Fprintf(root.ErrOrStderr(), "Error: %v\n", ee.Err)
		}
		return ee.Code
	}
	fmt.Fprintf(root.ErrOrStderr(), "Error: %v\n", err)
	return 1
}

// registryKind is how the bundle's check report records a root's registry.
func registryKind(custom bool) string {
	if custom {
		return kgwbundle.RegistryCustom
	}
	return kgwbundle.RegistryStock
}
