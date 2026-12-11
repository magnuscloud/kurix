package report

import (
	"fmt"
	"strings"

	"github.com/magnuscloud/kurix/internal/finops"
)

func usd(v float64) string {
	if v >= 100 || v <= -100 {
		return fmt.Sprintf("$%s", commas(int64(v+0.5)))
	}
	return fmt.Sprintf("$%.2f", v)
}

func commas(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func pct(v float64) string {
	if v < 0 {
		return "unknown"
	}
	return fmt.Sprintf("%.0f%%", v)
}

// FinOpsDoc builds the cost and savings report.
func FinOpsDoc(f *finops.Report) *Doc {
	d := &Doc{Title: "Kurix FinOps report"}
	d.h(1, "Kurix FinOps report: "+dash(f.Context))
	d.p(fmt.Sprintf("Generated %s · %s %s · monthly estimates in %s from list prices", stamp(f.GeneratedAt), strings.ToUpper(dash(f.Provider)), dash(f.Region), f.Currency))
	d.quote(finops.Disclaimer, "unknown")

	s := f.Summary
	tone := "healthy"
	if s.SavingsConservative > 0 {
		tone = "warning"
	}
	d.quote(fmt.Sprintf("Estimated cost %s a month. %d opportunities could save %s a month (up to %s if they all apply).", usd(s.Total), s.Opportunities, usd(s.SavingsConservative), usd(s.SavingsTotal)), tone)

	d.h(2, "Summary")
	rows := [][]string{
		{"Compute (nodes)", usd(s.Compute)},
		{"Storage (volumes)", usd(s.Storage)},
		{"Load balancers", usd(s.LoadBalancer)},
	}
	if s.ControlPlane > 0 {
		rows = append(rows, []string{"Control plane", usd(s.ControlPlane)})
	}
	rows = append(rows, []string{"Total", usd(s.Total)})
	d.table([]string{"Item", "Per month"}, rows)
	if s.UsageKnown {
		d.table([]string{"Where compute goes", "Per month"}, [][]string{
			{"Used by workloads", usd(s.Used)},
			{"Requested but idle", usd(s.RequestedIdle)},
			{"Unallocated node capacity", usd(s.Unallocated)},
		})
	}
	d.p(fmt.Sprintf("%d nodes (%d Spot): %.1f CPU cores and %.0f GiB allocatable, of which %.1f cores and %.0f GiB are requested.", s.Nodes, s.SpotNodes, s.CPUAllocatable, s.MemAllocatable, s.CPURequested, s.MemRequested))
	d.p("Usage: " + usageLine(f))

	d.h(2, "Cost by namespace")
	var nr [][]string
	for _, n := range f.Namespaces {
		nr = append(nr, []string{n.Name, usd(n.Total), usd(n.Compute), usd(n.Storage), usd(n.LoadBalancer), pct(n.Efficiency), usd(n.Savings)})
	}
	d.table([]string{"Namespace", "Total", "Compute", "Storage", "LB", "Efficiency", "Savings"}, nr)

	d.h(2, "Nodes")
	var ndr [][]string
	for _, n := range f.Nodes {
		ndr = append(ndr, []string{n.Name, n.Group, n.InstanceType, spotWord(n.Spot), usd(n.Monthly), fmt.Sprintf("%.0f%%", n.PackingPct), strings.Join(n.Flags, ", ")})
	}
	d.table([]string{"Node", "Group", "Type", "Capacity", "Per month", "Packed", "Flags"}, ndr)

	d.h(2, "Savings opportunities")
	if len(f.Opportunities) == 0 {
		d.p("No opportunities found.")
	}
	var orows [][]string
	for _, o := range f.Opportunities {
		orows = append(orows, []string{o.Priority, o.Title, o.Resource.String(), usd(o.MonthlySavings), o.Risk, o.Confidence})
	}
	d.table([]string{"Priority", "Opportunity", "Resource", "Per month", "Risk", "Confidence"}, orows)
	for _, o := range f.Opportunities {
		d.h(3, fmt.Sprintf("%s %s: %s", o.Priority, o.Title, o.Resource))
		d.quote(o.Message, riskTone(o.Risk))
		d.p("Evidence:")
		for _, e := range o.Evidence {
			d.li(0, e)
		}
		d.p("Suggested action (" + readOnlyNote + "): " + o.Action)
		if o.Command != "" {
			d.code(o.Command)
		}
		for _, c := range o.Caveats {
			d.li(0, "Caveat: "+c)
		}
	}

	d.h(2, "How these numbers are made")
	for _, src := range f.Pricing.Sources {
		d.li(0, "Price source: "+src)
	}
	for _, n := range f.Notes {
		d.li(0, n)
	}
	d.p("Kurix reads the cluster only (GET/LIST) and public price lists. Each opportunity is a deterministic rule over the numbers cited; no AI model was used.")
	return d
}

func usageLine(f *finops.Report) string {
	u := f.Usage
	if !u.Available {
		return "not available. " + u.Reason
	}
	return fmt.Sprintf("%s, %s (confidence %s)", u.Source, u.Window, strings.ToLower(u.Confidence))
}

func spotWord(spot bool) string {
	if spot {
		return "Spot"
	}
	return "On-Demand"
}

func riskTone(r string) string {
	switch r {
	case "High":
		return "critical"
	case "Medium":
		return "warning"
	}
	return "unknown"
}
