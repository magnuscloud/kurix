package rca

import (
	"context"
	"sort"
	"strings"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// Engine adds Diagnose to an inspector, for callers that hold one
// directly (the demo cluster, the CLI).
type Engine struct{ *inspect.Inspector }

// Diagnose diagnoses one workload on the inspector's cluster.
func (e Engine) Diagnose(ctx context.Context, t Target) (*Report, error) {
	return Diagnose(ctx, e.Inspector, t, Options{Context: e.ContextName()})
}

// DiagnoseAll diagnoses every workload behind the health findings.
func (e Engine) DiagnoseAll(ctx context.Context, h *inspect.ClusterHealth, max int) []*Report {
	return DiagnoseFindings(ctx, e.Inspector, h, Options{Context: e.ContextName()}, max)
}

// Diagnosable says whether a health finding's kind can be diagnosed.
func Diagnosable(kind string) bool {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "Pod":
		return true
	}
	return false
}

// TargetOf is the workload a health finding is about.
func TargetOf(f inspect.Finding) (Target, bool) {
	ns, name, ok := strings.Cut(f.Name, "/")
	if !ok || !Diagnosable(f.Kind) {
		return Target{}, false
	}
	return Target{Kind: f.Kind, Namespace: ns, Name: name}, true
}

// DiagnoseFindings diagnoses the workloads behind the findings, most
// severe first, at most max of them. Failures are skipped: the report
// still has the health finding.
func DiagnoseFindings(ctx context.Context, src Source, h *inspect.ClusterHealth, o Options, max int) []*Report {
	findings := append([]inspect.Finding{}, h.Findings...)
	sort.SliceStable(findings, func(i, j int) bool { return rank(findings[i].Severity) > rank(findings[j].Severity) })
	var out []*Report
	seen := map[string]bool{}
	for _, f := range findings {
		t, ok := TargetOf(f)
		if ok {
			t = Owner(ctx, src.Clientset(), t)
		}
		if !ok || seen[t.String()] {
			continue
		}
		seen[t.String()] = true
		if ctx.Err() != nil || len(out) == max {
			break
		}
		if r, err := Diagnose(ctx, src, t, o); err == nil {
			out = append(out, r)
		}
	}
	// Explained problems first, then the unknowns.
	score := func(r *Report) int {
		if len(r.Causes) > 0 {
			return 10 + r.Causes[0].Confidence.rank()
		}
		return rank(r.Status)
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	return out
}
