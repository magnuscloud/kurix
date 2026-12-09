package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/version"
)

// readCommand wraps the boilerplate shared by read-only subcommands:
// validate flags, connect, fetch, then render as JSON or a table.
func readCommand(g *globalOptions, cmd *cobra.Command, fetch func(cmd *cobra.Command, in *inspect.Inspector) (any, error), table func(p *printer, v any)) *cobra.Command {
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := g.validateOutput(); err != nil {
			return err
		}
		in, err := g.inspector()
		defer g.closeConn()
		if err != nil {
			return err
		}
		v, err := fetch(cmd, in)
		if err != nil {
			return err
		}
		p := newPrinter(cmd.OutOrStdout())
		if g.output == "json" {
			return p.json(v)
		}
		table(p, v)
		return p.flush()
	}
	return cmd
}

func newHealthCommand(g *globalOptions) *cobra.Command {
	return readCommand(g, &cobra.Command{
		Use:   "health",
		Short: "Show an overall cluster health assessment",
		Args:  cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return in.Health(ctx)
	}, func(p *printer, v any) { printHealth(p, v.(*inspect.ClusterHealth)) })
}

func newNodesCommand(g *globalOptions) *cobra.Command {
	return readCommand(g, &cobra.Command{
		Use:     "nodes",
		Aliases: []string{"node", "no"},
		Short:   "List nodes with readiness and pressure conditions",
		Args:    cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return in.Nodes(ctx)
	}, func(p *printer, v any) { printNodes(p, v.([]inspect.NodeInfo)) })
}

func newPodsCommand(g *globalOptions) *cobra.Command {
	var ns string
	var unhealthy bool
	cmd := readCommand(g, &cobra.Command{
		Use:     "pods",
		Aliases: []string{"pod", "po"},
		Short:   "List pods with status, restarts and failure reasons",
		Args:    cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		pods, err := in.Pods(ctx, ns)
		if err != nil || !unhealthy {
			return pods, err
		}
		out := pods[:0]
		for _, p := range pods {
			if p.Status != inspect.StatusHealthy {
				out = append(out, p)
			}
		}
		return out, nil
	}, func(p *printer, v any) { printPods(p, v.([]inspect.PodInfo)) })
	cmd.Flags().StringVarP(&ns, "namespace", "n", "", "namespace (default: all namespaces)")
	allNamespacesFlag(cmd)
	cmd.Flags().BoolVar(&unhealthy, "unhealthy", false, "show only pods that are not healthy")
	return cmd
}

func newDeploymentsCommand(g *globalOptions) *cobra.Command {
	var ns string
	cmd := readCommand(g, &cobra.Command{
		Use:     "deployments",
		Aliases: []string{"deployment", "deploy"},
		Short:   "List deployments and their availability",
		Args:    cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return in.Deployments(ctx, ns)
	}, func(p *printer, v any) { printDeployments(p, v.([]inspect.DeploymentInfo)) })
	cmd.Flags().StringVarP(&ns, "namespace", "n", "", "namespace (default: all namespaces)")
	allNamespacesFlag(cmd)
	return cmd
}

func newEventsCommand(g *globalOptions) *cobra.Command {
	f := inspect.EventFilter{}
	cmd := readCommand(g, &cobra.Command{
		Use:     "events",
		Aliases: []string{"event", "ev"},
		Short:   "List recent cluster events, newest first",
		Args:    cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return in.Events(ctx, f)
	}, func(p *printer, v any) { printEvents(p, v.([]inspect.EventInfo)) })
	cmd.Flags().StringVarP(&f.Namespace, "namespace", "n", "", "namespace (default: all namespaces)")
	allNamespacesFlag(cmd)
	cmd.Flags().BoolVarP(&f.WarningOnly, "warnings", "w", false, "show only Warning events")
	cmd.Flags().IntVar(&f.Limit, "limit", 50, "maximum number of events (0 for all)")
	return cmd
}

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the Kurix version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "kurix %s (commit %s, built %s)\n",
				version.Version, version.Commit, version.Date)
		},
	}
}

func join(s []string) string {
	if len(s) == 0 {
		return "-"
	}
	return strings.Join(s, ",")
}

// allNamespacesFlag accepts kubectl's -A/--all-namespaces, which is the
// default anyway, so muscle memory does not end in an error.
func allNamespacesFlag(cmd *cobra.Command) {
	cmd.Flags().BoolP("all-namespaces", "A", false, "all namespaces (the default unless -n is given)")
}
