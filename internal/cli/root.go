// Package cli implements the kurix command-line interface.
package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
)

// globalOptions are flags shared by every subcommand.
type globalOptions struct {
	kubeconfig string
	context    string
	output     string
	timeout    time.Duration
	demo       bool
}

// NewRootCommand builds the full command tree.
func NewRootCommand() *cobra.Command {
	g := &globalOptions{}
	root := &cobra.Command{
		Use:   "kurix",
		Short: "Kurix: Intelligent Kubernetes Operations",
		Long: `Kurix connects to a Kubernetes cluster, assesses its health and helps
engineers find the root cause of operational problems.

Phase 1 is strictly read-only: Kurix never modifies your cluster.`,
		SilenceUsage: true,
	}
	pf := root.PersistentFlags()
	pf.StringVar(&g.kubeconfig, "kubeconfig", "", "path to kubeconfig (defaults to $KUBECONFIG or ~/.kube/config)")
	pf.StringVar(&g.context, "context", "", "kubeconfig context to use")
	pf.StringVarP(&g.output, "output", "o", "table", "output format: table or json")
	pf.DurationVar(&g.timeout, "timeout", 30*time.Second, "timeout for cluster requests")
	pf.BoolVar(&g.demo, "demo", false, "use a built-in synthetic sample cluster instead of a real one")

	root.AddCommand(
		newHealthCommand(g),
		newNodesCommand(g),
		newPodsCommand(g),
		newDeploymentsCommand(g),
		newEventsCommand(g),
		newServeCommand(g),
		newVersionCommand(),
	)
	return root
}

// connect returns a client for the cluster selected by the global flags
// (or the synthetic demo cluster).
func (g *globalOptions) connect() (*kube.Client, error) {
	if g.demo {
		return &kube.Client{Clientset: demo.Clientset(), ContextName: demo.ContextName, Host: "in-memory (synthetic data)"}, nil
	}
	return kube.New(kube.Options{Kubeconfig: g.kubeconfig, Context: g.context})
}

// inspector connects to the cluster selected by the global flags.
func (g *globalOptions) inspector() (*inspect.Inspector, error) {
	c, err := g.connect()
	if err != nil {
		return nil, err
	}
	return inspect.New(c.Clientset, c.ContextName, c.Host), nil
}

func (g *globalOptions) ctx(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, g.timeout)
}

func (g *globalOptions) validateOutput() error {
	if g.output != "table" && g.output != "json" {
		return fmt.Errorf("unsupported output %q (use table or json)", g.output)
	}
	return nil
}
