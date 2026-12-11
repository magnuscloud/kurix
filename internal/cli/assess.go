package cli

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/fleet"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/onboard"
	"github.com/magnuscloud/kurix/internal/rca"
)

func assessFlags(area string, system bool) (assess.Options, error) {
	o := assess.Options{IncludeSystem: system, Area: assess.Area(strings.ToLower(area))}
	switch o.Area {
	case "", assess.Network, assess.Security, assess.Config:
		return o, nil
	}
	return o, fmt.Errorf("unsupported area %q (use network, security or config)", area)
}

func newAssessCommand(g *globalOptions) *cobra.Command {
	var area string
	var system bool
	cmd := readCommand(g, &cobra.Command{
		Use:   "assess",
		Short: "Assess networking, security and configuration (read-only)",
		Long: `Run Kurix's networking (Services, endpoints, DNS, Ingress, NetworkPolicy),
security (privileged and root containers, host access, RBAC) and
configuration (requests and limits, probes, quotas, Pod Security) checks.
Every finding cites the fields or events it is based on.

Examples:
  kurix assess
  kurix assess --area security -o json`,
		Args: cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		o, err := assessFlags(area, system)
		if err != nil {
			return nil, err
		}
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return assess.Run(ctx, in, o)
	}, func(p *printer, v any) { printAssessment(p, v.(*assess.Report)) })
	cmd.Flags().StringVar(&area, "area", "", "network, security or config (default all)")
	cmd.Flags().BoolVar(&system, "include-system", false, "also assess kube-* and *-system namespaces")
	return cmd
}

func printAssessment(p *printer, a *assess.Report) {
	fmt.Fprintf(p.tw, "Cluster:\t%s\n", dash(a.Context))
	fmt.Fprintf(p.tw, "Findings:\t%d high, %d medium, %d low\n", a.Counts.High, a.Counts.Medium, a.Counts.Low)
	for _, s := range a.Areas {
		fmt.Fprintf(p.tw, "%s:\t%d of %d checks passed; %d high, %d medium, %d low\n", s.Title, s.Passed, s.Checks, s.Counts.High, s.Counts.Medium, s.Counts.Low)
	}
	if len(a.SkippedNamespaces) > 0 {
		fmt.Fprintf(p.tw, "Not assessed:\t%s (system; use --include-system)\n", strings.Join(a.SkippedNamespaces, ", "))
	}
	_ = p.flush()
	fmt.Fprintln(p.w)
	p.row("SEVERITY", "CHECK", "RESOURCE", "FINDING")
	for _, f := range a.Findings {
		p.row(f.Severity, f.Check, f.Resource.String(), truncate(f.Message, 110))
	}
	_ = p.flush()
	for _, n := range a.Notes {
		fmt.Fprintln(p.w, "Note:", n)
	}
}

func newClustersCommand(g *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "clusters",
		Short: "Scan every kubeconfig context: health and assessment side by side",
		Long: `Read every context Kurix can reach (including AWS contexts written by
kurix aws configure, opening their SSM tunnel for the scan) and summarise
health and assessment findings per cluster. Read-only.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.validateOutput(); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), g.timeout+90*time.Second)
			defer cancel()
			var o *fleet.Overview
			if g.demo {
				o = demoFleet{}.scan(ctx)
			} else {
				paths, err := onboard.DefaultPaths()
				if err != nil {
					return err
				}
				m := connect.New(g.kubeOptions(), paths, nil)
				defer m.Close()
				if o, err = m.ScanAll(ctx); err != nil {
					return err
				}
			}
			p := newPrinter(cmd.OutOrStdout())
			if g.output == "json" {
				return p.json(o)
			}
			p.row("CONTEXT", "STATUS", "NODES", "PODS", "CRITICAL", "WARNING", "HIGH", "MEDIUM", "LOW", "NOTE")
			for _, c := range o.Clusters {
				if c.Status == "" {
					p.row(c.Context, "Unreachable", "-", "-", "-", "-", "-", "-", "-", truncate(c.Error, 80))
					continue
				}
				p.row(c.Context, c.Status, fmt.Sprintf("%d/%d", c.Nodes.Ready, c.Nodes.Total), fmt.Sprintf("%d (%d unhealthy)", c.Pods.Total, c.Pods.Unhealthy),
					c.Critical, c.Warning, c.Assessment.High, c.Assessment.Medium, c.Assessment.Low, truncate(c.Error, 60))
			}
			return p.flush()
		},
	}
}

// localEngine adds assessments and the multi-cluster view to an
// in-process engine (the demo cluster).
type localEngine struct {
	rca.Engine
	fleet demoFleet
}

func (e localEngine) Assess(ctx context.Context, o assess.Options) (*assess.Report, error) {
	return assess.Run(ctx, e.Inspector, o)
}

func (e localEngine) FinOps(ctx context.Context) (*finops.Report, error) {
	return finops.Run(ctx, e.Inspector, finops.Options{Settings: demoFinOpsConfig.Get(demo.ContextName), Prices: demo.Prices()})
}

// The demo keeps its pricing choices for this run only.
var demoFinOpsConfig = &demoSettings{}

type demoSettings struct {
	mu sync.Mutex
	s  finops.Settings
}

func (d *demoSettings) Get(string) finops.Settings { d.mu.Lock(); defer d.mu.Unlock(); return d.s }

func (e localEngine) FinOpsSettings() (string, finops.Settings) {
	return demo.ContextName, demoFinOpsConfig.Get("")
}

func (e localEngine) SetFinOpsSettings(s finops.Settings) error {
	demoFinOpsConfig.mu.Lock()
	demoFinOpsConfig.s = s.Normalised()
	demoFinOpsConfig.mu.Unlock()
	return nil
}

func (e localEngine) Fleet(ctx context.Context, _ bool) (*fleet.Overview, error) {
	return e.fleet.scan(ctx), nil
}

// demoFleet is the demo cluster and its synthetic siblings. Scans are
// in-memory, so every request scans them all.
type demoFleet struct{ main *inspect.Inspector }

func (d demoFleet) scan(ctx context.Context) *fleet.Overview {
	main := d.main
	if main == nil {
		c := demoClient()
		main = inspect.New(c.Clientset, c.ContextName, c.Host)
	}
	clusters := []fleet.Cluster{{Context: demo.ContextName, Source: "demo", Account: "demo (000000000000)", Region: "us-east-1", Active: true}}
	opens := []fleet.Open{func(context.Context) (*inspect.Inspector, func(), error) { return main, nil, nil }}
	for _, m := range demo.Fleet() {
		in := inspect.New(m.Clientset, m.Context, "in-memory (synthetic data)")
		clusters = append(clusters, fleet.Cluster{Context: m.Context, Source: "demo", Account: m.Account, Region: m.Region})
		opens = append(opens, func(context.Context) (*inspect.Inspector, func(), error) { return in, nil, nil })
	}
	fleet.ScanAll(ctx, clusters, opens, 3, 30*time.Second)
	return fleet.Summarise(clusters)
}
