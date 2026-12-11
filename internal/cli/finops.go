package cli

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// finopsOptions are the pricing settings and price book for in's cluster.
func finopsOptions(in *inspect.Inspector) finops.Options {
	if in.ContextName() == demo.ContextName {
		return finops.Options{Prices: demo.Prices()}
	}
	o := finops.Options{Settings: finops.DefaultConfig().Get(in.ContextName()), Prices: finops.DefaultPriceBook()}
	if paths, err := onboard.DefaultPaths(); err == nil {
		if api, err := onboard.PriceAPIForContext(paths, in.ContextName()); err == nil {
			o.AWS = api
		} else {
			o.AWSNote = "Live AWS prices need a cluster added with Connect AWS (" + err.Error() + ")."
		}
	}
	return o
}

func newFinOpsCommand(g *globalOptions) *cobra.Command {
	var top int
	cmd := readCommand(g, &cobra.Command{
		Use:   "finops",
		Short: "Estimate cluster cost and find savings (read-only)",
		Long: `Estimate what the cluster costs per month from public list prices, split by
namespace, workload and node, and rank the ways to spend less. Costs are
estimates, not your cloud bill. Kurix only reads; opportunities are
recommendations.

Examples:
  kurix finops
  kurix finops --top 5 -o json
  kurix report --scope finops --format pdf --out finops.pdf`,
		Args: cobra.NoArgs,
	}, func(cmd *cobra.Command, in *inspect.Inspector) (any, error) {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		return finops.Run(ctx, in, finopsOptions(in))
	}, func(p *printer, v any) { printFinOps(p, v.(*finops.Report), top) })
	cmd.Flags().IntVar(&top, "top", 10, "how many opportunities to list")
	return cmd
}

func printFinOps(p *printer, f *finops.Report, top int) {
	s := f.Summary
	fmt.Fprintf(p.tw, "Cluster:\t%s (%s %s)\n", dash(f.Context), dash(f.Provider), f.Region)
	fmt.Fprintf(p.tw, "Estimated cost:\t$%.0f a month (compute $%.0f, storage $%.0f, load balancers $%.0f, control plane $%.0f)\n", s.Total, s.Compute, s.Storage, s.LoadBalancer, s.ControlPlane)
	if s.UsageKnown {
		fmt.Fprintf(p.tw, "Compute is:\t$%.0f used, $%.0f requested but idle, $%.0f unallocated\n", s.Used, s.RequestedIdle, s.Unallocated)
	}
	fmt.Fprintf(p.tw, "Savings:\t$%.0f a month conservatively, up to $%.0f (%d opportunities)\n", s.SavingsConservative, s.SavingsTotal, s.Opportunities)
	_ = p.flush()
	fmt.Fprintln(p.w)
	p.row("NAMESPACE", "PER MONTH", "COMPUTE", "STORAGE", "EFFICIENCY", "SAVINGS")
	for _, n := range f.Namespaces {
		eff := "-"
		if n.Efficiency >= 0 {
			eff = fmt.Sprintf("%.0f%%", n.Efficiency)
		}
		p.row(n.Name, fmt.Sprintf("$%.2f", n.Total), fmt.Sprintf("$%.2f", n.Compute), fmt.Sprintf("$%.2f", n.Storage), eff, fmt.Sprintf("$%.2f", n.Savings))
	}
	_ = p.flush()
	fmt.Fprintln(p.w)
	ops := append([]finops.Opportunity(nil), f.Opportunities...)
	sort.SliceStable(ops, func(i, j int) bool { return ops[i].Score > ops[j].Score })
	if top > 0 && len(ops) > top {
		ops = ops[:top]
	}
	p.row("PRIORITY", "SAVES/MONTH", "RISK", "OPPORTUNITY", "RESOURCE")
	for _, o := range ops {
		p.row(o.Priority, fmt.Sprintf("$%.2f", o.MonthlySavings), o.Risk, o.Title, o.Resource.String())
	}
	_ = p.flush()
	fmt.Fprintln(p.w, "Note:", finops.Disclaimer)
}
