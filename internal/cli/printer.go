package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
)

type printer struct {
	w  io.Writer
	tw *tabwriter.Writer
}

func newPrinter(w io.Writer) *printer {
	return &printer{w: w, tw: tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)}
}

func (p *printer) json(v any) error {
	enc := json.NewEncoder(p.w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (p *printer) row(cols ...any) {
	for i, c := range cols {
		if i > 0 {
			fmt.Fprint(p.tw, "\t")
		}
		fmt.Fprint(p.tw, c)
	}
	fmt.Fprintln(p.tw)
}

func (p *printer) flush() error { return p.tw.Flush() }

// age renders a duration the way kubectl does (e.g. 5m, 3h, 12d).
func age(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func printHealth(p *printer, h *inspect.ClusterHealth) {
	fmt.Fprintf(p.tw, "Cluster:\t%s (%s)\n", dash(h.Context), dash(h.Server))
	fmt.Fprintf(p.tw, "Version:\t%s\n", dash(h.Version))
	fmt.Fprintf(p.tw, "Status:\t%s\n", h.Status)
	if contains(h.Unreadable, "nodes") {
		fmt.Fprintf(p.tw, "Nodes:\tnot readable with these credentials\n")
	} else {
		fmt.Fprintf(p.tw, "Nodes:\t%d total, %d ready, %d not ready, %d under pressure, %d cordoned\n",
			h.Nodes.Total, h.Nodes.Ready, h.Nodes.NotReady, h.Nodes.Pressure, h.Nodes.Cordoned)
	}
	fmt.Fprintf(p.tw, "Pods:\t%d total, %d running, %d pending, %d failed, %d unhealthy, %d restarts\n",
		h.Pods.Total, h.Pods.Running, h.Pods.Pending, h.Pods.Failed, h.Pods.Unhealthy, h.Pods.Restarts)
	fmt.Fprintf(p.tw, "Deployments:\t%d total, %d available, %d degraded, %d unavailable\n",
		h.Deployments.Total, h.Deployments.Available, h.Deployments.Degraded, h.Deployments.Unavailable)
	if h.Jobs.Total+h.Jobs.CronJobs > 0 {
		fmt.Fprintf(p.tw, "Jobs:\t%d total, %d active, %d succeeded, %d failed; %d CronJobs (%d suspended)\n",
			h.Jobs.Total, h.Jobs.Active, h.Jobs.Succeeded, h.Jobs.Failed, h.Jobs.CronJobs, h.Jobs.SuspendedCronJobs)
	}
	if h.Volumes.Total > 0 {
		fmt.Fprintf(p.tw, "Volume claims:\t%d total, %d bound, %d pending, %d lost\n", h.Volumes.Total, h.Volumes.Bound, h.Volumes.Pending, h.Volumes.Lost)
	}
	fmt.Fprintf(p.tw, "Warning events:\t%d\n", h.WarningEvents)
	if len(h.Unreadable) > 0 {
		fmt.Fprintf(p.tw, "Not readable:\t%s (no permission; not assessed)\n", strings.Join(h.Unreadable, ", "))
	}
	p.row()

	p.row("NAMESPACE", "STATUS", "PODS", "UNHEALTHY PODS", "DEPLOYMENTS", "UNAVAILABLE")
	for _, n := range h.Namespaces {
		p.row(n.Name, n.Status, n.Pods, n.UnhealthyPods, n.Deployments, n.UnavailableDeploys)
	}

	if len(h.Findings) > 0 {
		p.row()
		p.row("SEVERITY", "KIND", "NAME", "FINDING")
		for _, f := range h.Findings {
			p.row(f.Severity, f.Kind, dash(f.Name), truncate(f.Message, 240))
			if len(f.Evidence) > 0 {
				p.row("", "", "", "  event: "+truncate(f.Evidence[0], 150))
			}
		}
	}
}

func printNodes(p *printer, nodes []inspect.NodeInfo) {
	p.row("NAME", "STATUS", "ROLES", "CONDITIONS", "PODS", "CPU", "MEMORY", "VERSION", "AGE")
	for _, n := range nodes {
		st := string(n.Status)
		if n.Unschedulable {
			st += ",Cordoned"
		}
		p.row(n.Name, st, join(n.Roles), join(n.Conditions), n.PodCount, n.CPUAllocatable, n.MemAllocatable, n.KubeletVersion, age(n.CreatedAt))
	}
}

func printPods(p *printer, pods []inspect.PodInfo) {
	p.row("NAMESPACE", "NAME", "STATUS", "PHASE", "REASON", "READY", "RESTARTS", "NODE", "AGE")
	for _, x := range pods {
		p.row(x.Namespace, x.Name, x.Status, x.Phase, dash(x.Reason), x.Ready, x.Restarts, dash(x.Node), age(x.CreatedAt))
	}
}

func printDeployments(p *printer, deps []inspect.DeploymentInfo) {
	p.row("NAMESPACE", "NAME", "STATUS", "READY", "UP-TO-DATE", "AVAILABLE", "AGE")
	for _, d := range deps {
		p.row(d.Namespace, d.Name, d.Status, fmt.Sprintf("%d/%d", d.Ready, d.Desired), d.UpToDate, d.Available, age(d.CreatedAt))
	}
}

func printEvents(p *printer, evs []inspect.EventInfo) {
	p.row("LAST SEEN", "NAMESPACE", "TYPE", "REASON", "OBJECT", "COUNT", "MESSAGE")
	for _, e := range evs {
		p.row(age(e.LastSeen), dash(e.Namespace), e.Type, e.Reason, e.Object, e.Count, truncate(e.Message, 100))
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
