// Package cli implements the kurix command-line interface.
package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// globalOptions are flags shared by every subcommand.
type globalOptions struct {
	kubeconfig string
	context    string
	output     string
	timeout    time.Duration
	demo       bool

	conn *connect.Manager // set by inspector(); closed by closeConn()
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
	pf.StringVar(&g.kubeconfig, "kubeconfig", "", "path to kubeconfig (defaults to $KUBECONFIG or ~/.kube/config, plus ~/.kurix/kubeconfig)")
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
		newRCACommand(g),
		newReportCommand(g),
		newAssessCommand(g),
		newFinOpsCommand(g),
		newClustersCommand(g),
		newServeCommand(g),
		newAWSCommand(g),
		newContextsCommand(g),
		newTunnelCommand(g),
		newVersionCommand(),
	)
	return root
}

func (g *globalOptions) kubeOptions() kube.Options {
	return kube.Options{Kubeconfig: g.kubeconfig, Context: g.context}
}

// demoClient is the synthetic demo cluster.
func demoClient() *kube.Client {
	return &kube.Client{Clientset: demo.Clientset(), ContextName: demo.ContextName, Host: "in-memory (synthetic data)"}
}

// inspector connects to the cluster selected by the global flags,
// including contexts written by `kurix aws configure` (opening their SSM
// tunnel when they need one). Call closeConn when done.
func (g *globalOptions) inspector() (*inspect.Inspector, error) {
	if g.demo {
		c := demoClient()
		return demo.Wire(inspect.New(c.Clientset, c.ContextName, c.Host), c.Clientset), nil
	}
	paths, err := onboard.DefaultPaths()
	if err != nil {
		return nil, err
	}
	g.conn = connect.New(g.kubeOptions(), paths, nil)
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout+60*time.Second)
	defer cancel()
	if err := g.conn.Use(ctx, g.context); err != nil {
		return nil, err
	}
	return g.conn.Current()
}

func (g *globalOptions) closeConn() {
	if g.conn != nil {
		g.conn.Close()
	}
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
