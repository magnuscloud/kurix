package report

import (
	"fmt"
	"strings"

	"github.com/magnuscloud/kurix/internal/assess"
)

// AssessmentDoc builds the networking, security and configuration report.
func AssessmentDoc(a *assess.Report) *Doc {
	d := &Doc{Title: "Kurix assessment report"}
	title := "Kurix assessment"
	if len(a.Areas) == 1 {
		title = "Kurix " + strings.ToLower(a.Areas[0].Title) + " assessment"
	}
	d.h(1, title+": "+dash(a.Context))
	assessBlocks(d, a, 2, true)
	assessFooter(d)
	return d
}

func assessFooter(d *Doc) {
	d.p("Kurix reads the cluster only (GET/LIST). Each finding comes from a deterministic check against the fields and events cited; no AI model was used. Ingress TLS Secrets are checked for existence only; Secret values are never read.")
}

func sevTone(s assess.Severity) string {
	switch s {
	case assess.High:
		return "critical"
	case assess.Medium:
		return "warning"
	}
	return "unknown"
}

// assessBlocks writes the assessment. full adds evidence and fixes for
// every finding and the list of checks; otherwise only High and Medium
// findings get their evidence.
func assessBlocks(d *Doc, a *assess.Report, level int, full bool) {
	sc := a.Scanned
	d.p(fmt.Sprintf("Generated %s · %s, %s, %s, %s, %s, %s assessed", stamp(a.GeneratedAt),
		count(sc.Namespaces, "namespace", "namespaces"), count(sc.Workloads, "workload", "workloads"), count(sc.Services, "Service", "Services"),
		count(sc.Ingresses, "Ingress", "Ingresses"), count(sc.NetworkPolicies, "NetworkPolicy", "NetworkPolicies"), count(sc.RoleBindings, "role binding", "role bindings")))
	t := "healthy"
	switch {
	case a.Counts.High > 0:
		t = "critical"
	case a.Counts.Medium > 0:
		t = "warning"
	}
	d.quote(fmt.Sprintf("%d findings: %d high, %d medium, %d low.", a.Counts.Total(), a.Counts.High, a.Counts.Medium, a.Counts.Low), t)
	var rows [][]string
	for _, s := range a.Areas {
		rows = append(rows, []string{s.Title, fmt.Sprintf("%d of %d checks passed", s.Passed, s.Checks), fmt.Sprint(s.Counts.High), fmt.Sprint(s.Counts.Medium), fmt.Sprint(s.Counts.Low)})
	}
	d.table([]string{"Area", "Checks", "High", "Medium", "Low"}, rows)
	if len(a.SkippedNamespaces) > 0 {
		d.p("System namespaces not assessed for workloads, policies and quotas: " + strings.Join(a.SkippedNamespaces, ", ") + ".")
	}

	for _, s := range a.Areas {
		var fs []assess.Finding
		for _, f := range a.Findings {
			if f.Area == s.Area {
				fs = append(fs, f)
			}
		}
		d.h(level, s.Title)
		if len(fs) == 0 {
			d.p("Every check passed.")
			continue
		}
		var fr [][]string
		for _, f := range fs {
			fr = append(fr, []string{string(f.Severity), f.Check, f.Resource.String(), f.Message})
		}
		d.table([]string{"Severity", "Check", "Resource", "Finding"}, fr)
		for _, f := range fs {
			if !full && f.Severity == assess.Low {
				continue
			}
			d.h(level+1, fmt.Sprintf("%s %s: %s", f.Check, f.Title, f.Resource))
			d.quote(f.Message, sevTone(f.Severity))
			if len(f.Evidence) > 0 {
				d.p("Evidence:")
				for _, e := range f.Evidence {
					d.li(0, e)
				}
			}
			if f.Fix != "" {
				d.p("Suggested fix (" + readOnlyNote + "): " + f.Fix)
				if f.Command != "" {
					d.code(f.Command)
				}
			}
		}
	}
	if full {
		d.h(level, "Checks")
		var cr [][]string
		for _, c := range a.Checks {
			res := "passed"
			switch {
			case c.Skipped != "":
				res = "skipped: " + c.Skipped
			case c.Failed > 0:
				res = fmt.Sprintf("%d failed", c.Failed)
			}
			cr = append(cr, []string{c.ID, assess.AreaTitle(c.Area), c.Title, res})
		}
		d.table([]string{"Check", "Area", "What it looks for", "Result"}, cr)
	}
	if len(a.Notes) > 0 {
		d.h(level, "Notes")
		for _, n := range a.Notes {
			d.li(0, n)
		}
	}
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
