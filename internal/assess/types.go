// Package assess runs Kurix's networking, security and configuration
// assessments.
//
// Every check is a deterministic rule over objects read with GET/LIST.
// Each finding names the object, says what is wrong in words, and cites
// the exact fields or events it is based on. Nothing is written to the
// cluster and no AI model is involved. Secret values are never read: an
// Ingress TLS Secret is only checked for existence and its data is
// dropped at once.
package assess

import (
	"sort"
	"time"
)

// Severity ranks a finding.
type Severity string

const (
	High   Severity = "High"
	Medium Severity = "Medium"
	Low    Severity = "Low"
)

func (s Severity) rank() int {
	switch s {
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	}
	return 0
}

// Area groups checks.
type Area string

const (
	Network  Area = "network"
	Security Area = "security"
	Config   Area = "config"
)

// Areas in display order.
var Areas = []Area{Network, Security, Config}

// AreaTitle is the human name of an area.
func AreaTitle(a Area) string {
	switch a {
	case Network:
		return "Networking"
	case Security:
		return "Security and RBAC"
	case Config:
		return "Configuration"
	}
	return string(a)
}

// Resource identifies an object.
type Resource struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

func (r Resource) String() string {
	if r.Namespace == "" {
		return r.Kind + " " + r.Name
	}
	return r.Kind + " " + r.Namespace + "/" + r.Name
}

// Finding is one failed check on one object.
type Finding struct {
	Check    string   `json:"check"`
	Area     Area     `json:"area"`
	Severity Severity `json:"severity"`
	Title    string   `json:"title"`
	Resource Resource `json:"resource"`
	// Message says what is wrong with this object, in words.
	Message string `json:"message"`
	// Evidence is what the finding is based on: field paths and values,
	// matching objects, events.
	Evidence []string `json:"evidence"`
	// Fix is a suggestion. Kurix is read-only and applies nothing.
	Fix string `json:"fix,omitempty"`
	// Command is a kubectl command for the operator to inspect or fix
	// the object. Kurix never runs it.
	Command string `json:"command,omitempty"`
	// Workload is the workload to diagnose for root cause, when the
	// finding is a symptom of a failing workload.
	Workload *Resource `json:"workload,omitempty"`
}

// CheckResult is the outcome of one check across the cluster.
type CheckResult struct {
	ID       string   `json:"id"`
	Area     Area     `json:"area"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"` // the most severe finding, or the check's usual severity
	Why      string   `json:"why"`
	Failed   int      `json:"failed"`
	// Skipped says why the check could not run (permissions).
	Skipped string `json:"skipped,omitempty"`
}

// Counts are findings per severity.
type Counts struct {
	High   int `json:"high"`
	Medium int `json:"medium"`
	Low    int `json:"low"`
}

func (c *Counts) add(s Severity) {
	switch s {
	case High:
		c.High++
	case Medium:
		c.Medium++
	case Low:
		c.Low++
	}
}

// Total is the number of findings.
func (c Counts) Total() int { return c.High + c.Medium + c.Low }

// AreaSummary is the result of one area.
type AreaSummary struct {
	Area   Area   `json:"area"`
	Title  string `json:"title"`
	Counts Counts `json:"counts"`
	Checks int    `json:"checks"`
	Passed int    `json:"passed"`
}

// Scanned counts what the assessment looked at.
type Scanned struct {
	Namespaces      int `json:"namespaces"`
	Workloads       int `json:"workloads"`
	Pods            int `json:"pods"`
	Services        int `json:"services"`
	Ingresses       int `json:"ingresses"`
	NetworkPolicies int `json:"networkPolicies"`
	RoleBindings    int `json:"roleBindings"`
	ResourceQuotas  int `json:"resourceQuotas"`
}

// Report is the result of an assessment.
type Report struct {
	Context     string        `json:"context"`
	GeneratedAt time.Time     `json:"generatedAt"`
	Counts      Counts        `json:"counts"`
	Areas       []AreaSummary `json:"areas"`
	Checks      []CheckResult `json:"checks"`
	Findings    []Finding     `json:"findings"`
	Scanned     Scanned       `json:"scanned"`
	// SkippedNamespaces were left out of workload, policy and quota
	// checks (system namespaces, unless IncludeSystem).
	SkippedNamespaces []string `json:"skippedNamespaces,omitempty"`
	// Unreadable lists what Kurix had no permission to read.
	Unreadable []string `json:"unreadable,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

// Options select what to assess.
type Options struct {
	// Area limits the assessment to one area ("" for all).
	Area Area
	// IncludeSystem also assesses workloads, policies and quotas in
	// system namespaces (kube-*, *-system).
	IncludeSystem bool
}

// finish sorts findings and fills the summaries.
func (r *Report) finish(area Area) {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Severity != b.Severity {
			return a.Severity.rank() > b.Severity.rank()
		}
		if a.Check != b.Check {
			return a.Check < b.Check
		}
		return a.Resource.String() < b.Resource.String()
	})
	failed := map[string]int{}
	worst := map[string]Severity{}
	for _, f := range r.Findings {
		r.Counts.add(f.Severity)
		failed[f.Check]++
		if f.Severity.rank() > worst[f.Check].rank() {
			worst[f.Check] = f.Severity
		}
	}
	unreadable := map[string]bool{}
	for _, u := range r.Unreadable {
		unreadable[u] = true
	}
	r.Checks = r.Checks[:0]
	for _, c := range checks {
		if area != "" && c.Area != area {
			continue
		}
		cr := CheckResult{ID: c.ID, Area: c.Area, Title: c.Title, Severity: c.Severity, Why: c.Why, Failed: failed[c.ID]}
		if w := worst[c.ID]; w != "" {
			cr.Severity = w
		}
		for _, n := range c.Needs {
			if unreadable[n] {
				cr.Skipped = "no permission to read " + n
				break
			}
		}
		r.Checks = append(r.Checks, cr)
	}
	r.Areas = r.Areas[:0]
	for _, a := range Areas {
		if area != "" && a != area {
			continue
		}
		s := AreaSummary{Area: a, Title: AreaTitle(a)}
		for _, f := range r.Findings {
			if f.Area == a {
				s.Counts.add(f.Severity)
			}
		}
		for _, c := range r.Checks {
			if c.Area == a {
				s.Checks++
				if c.Failed == 0 && c.Skipped == "" {
					s.Passed++
				}
			}
		}
		r.Areas = append(r.Areas, s)
	}
}
