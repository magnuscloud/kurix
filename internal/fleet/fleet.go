// Package fleet summarises every cluster Kurix can reach: health and
// assessment counts side by side. Scanning is read-only, like every other
// view; a cluster that cannot be reached is reported, not fatal.
package fleet

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/inspect"
)

// Cluster is what Kurix knows about one context.
type Cluster struct {
	Context string `json:"context"`
	Source  string `json:"source"`            // aws or kubeconfig (or demo)
	Access  string `json:"access,omitempty"`  // direct or ssm
	Account string `json:"account,omitempty"` // AWS account name
	Region  string `json:"region,omitempty"`
	Server  string `json:"server,omitempty"`
	Active  bool   `json:"active"`
	// Switchable is true when the UI can switch to this context.
	Switchable bool `json:"switchable"`

	// Scanned is set once the cluster was read.
	Scanned    bool       `json:"scanned"`
	ScannedAt  *time.Time `json:"scannedAt,omitempty"`
	DurationMS int64      `json:"durationMs,omitempty"`
	Error      string     `json:"error,omitempty"`

	Status      inspect.Status            `json:"status,omitempty"`
	Version     string                    `json:"version,omitempty"`
	Nodes       inspect.NodeSummary       `json:"nodes"`
	Pods        inspect.PodSummary        `json:"pods"`
	Deployments inspect.DeploymentSummary `json:"deployments"`
	// Health findings by severity.
	Critical int `json:"critical"`
	Warning  int `json:"warning"`
	// Assessment findings by severity, per area.
	Assessment assess.Counts                 `json:"assessment"`
	Areas      map[assess.Area]assess.Counts `json:"areas,omitempty"`
	Top        []Top                         `json:"top,omitempty"`
}

// Top is one of a cluster's most severe problems.
type Top struct {
	Severity string `json:"severity"`
	Kind     string `json:"kind"` // health or the assessment area
	Text     string `json:"text"`
}

// Overview is the fleet.
type Overview struct {
	Clusters []Cluster `json:"clusters"`
	// Scanning is true while a background scan is running.
	Scanning bool `json:"scanning,omitempty"`
	Totals   struct {
		Clusters    int           `json:"clusters"`
		Scanned     int           `json:"scanned"`
		Unreachable int           `json:"unreachable"`
		Critical    int           `json:"critical"`
		Warning     int           `json:"warning"`
		Nodes       int           `json:"nodes"`
		Pods        int           `json:"pods"`
		Assessment  assess.Counts `json:"assessment"`
	} `json:"totals"`
}

// Open connects to a cluster for a scan; close releases it.
type Open func(ctx context.Context) (in *inspect.Inspector, close func(), err error)

// Scan reads one cluster's health and assessment into c.
func Scan(ctx context.Context, c *Cluster, open Open) {
	start := time.Now()
	defer func() {
		now := time.Now().UTC()
		c.Scanned, c.ScannedAt, c.DurationMS = true, &now, time.Since(start).Milliseconds()
	}()
	in, closeFn, err := open(ctx)
	if err != nil {
		c.Error = err.Error()
		return
	}
	if closeFn != nil {
		defer closeFn()
	}
	var (
		wg   sync.WaitGroup
		h    *inspect.ClusterHealth
		a    *assess.Report
		herr error
		aerr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); h, herr = in.Health(ctx) }()
	go func() { defer wg.Done(); a, aerr = assess.Run(ctx, in, assess.Options{}) }()
	wg.Wait()
	if herr != nil {
		c.Error = herr.Error()
		return
	}
	c.Error = ""
	c.Status, c.Version, c.Nodes, c.Pods, c.Deployments = h.Status, h.Version, h.Nodes, h.Pods, h.Deployments
	if c.Server == "" {
		c.Server = h.Server
	}
	c.Critical, c.Warning = 0, 0
	c.Top = nil
	for _, f := range h.Findings {
		switch f.Severity {
		case inspect.StatusCritical:
			c.Critical++
		case inspect.StatusWarning:
			c.Warning++
		}
	}
	findings := append([]inspect.Finding{}, h.Findings...)
	sort.SliceStable(findings, func(i, j int) bool { return rank(findings[i].Severity) > rank(findings[j].Severity) })
	for _, f := range findings {
		if len(c.Top) == 3 || f.Severity == inspect.StatusUnknown {
			break
		}
		c.Top = append(c.Top, Top{Severity: string(f.Severity), Kind: "health", Text: f.Kind + " " + f.Name + ": " + f.Message})
	}
	if aerr != nil {
		c.Error = "assessment: " + aerr.Error()
		return
	}
	c.Assessment = a.Counts
	c.Areas = map[assess.Area]assess.Counts{}
	for _, s := range a.Areas {
		c.Areas[s.Area] = s.Counts
	}
	for _, f := range a.Findings {
		if len(c.Top) >= 5 || f.Severity != assess.High {
			break
		}
		c.Top = append(c.Top, Top{Severity: string(f.Severity), Kind: string(f.Area), Text: f.Resource.String() + ": " + f.Title})
	}
}

func rank(s inspect.Status) int {
	switch s {
	case inspect.StatusCritical:
		return 3
	case inspect.StatusWarning:
		return 2
	case inspect.StatusUnknown:
		return 1
	}
	return 0
}

// ScanAll scans clusters, at most parallel at a time, each within
// perCluster. opens[i] opens clusters[i].
func ScanAll(ctx context.Context, clusters []Cluster, opens []Open, parallel int, perCluster time.Duration) {
	if parallel < 1 {
		parallel = 1
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i := range clusters {
		if opens[i] == nil {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := ctx, context.CancelFunc(func() {})
			if perCluster > 0 {
				cctx, cancel = context.WithTimeout(ctx, perCluster)
			}
			defer cancel()
			Scan(cctx, &clusters[i], opens[i])
		}(i)
	}
	wg.Wait()
}

// Summarise fills the totals and sorts clusters: active first, then the
// worst, then by name.
func Summarise(clusters []Cluster) *Overview {
	o := &Overview{Clusters: clusters}
	sort.SliceStable(o.Clusters, func(i, j int) bool {
		a, b := o.Clusters[i], o.Clusters[j]
		if a.Active != b.Active {
			return a.Active
		}
		return a.Context < b.Context
	})
	t := &o.Totals
	t.Clusters = len(clusters)
	for _, c := range clusters {
		if !c.Scanned {
			continue
		}
		t.Scanned++
		if c.Error != "" && c.Status == "" {
			t.Unreachable++
			continue
		}
		t.Critical += c.Critical
		t.Warning += c.Warning
		t.Nodes += c.Nodes.Total
		t.Pods += c.Pods.Total
		t.Assessment.High += c.Assessment.High
		t.Assessment.Medium += c.Assessment.Medium
		t.Assessment.Low += c.Assessment.Low
	}
	return o
}
