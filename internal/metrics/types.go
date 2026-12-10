// Package metrics draws history charts (CPU, memory, network, restarts) from
// the cluster's own Prometheus, reached read-only through the Kubernetes API
// server's service proxy, so it needs no extra port, credential or tunnel.
package metrics

import "errors"

// Scopes a chart can be drawn for.
const (
	ScopeNode      = "node"
	ScopePod       = "pod"
	ScopeWorkload  = "workload" // a Deployment, StatefulSet, DaemonSet, ReplicaSet or Job
	ScopeNamespace = "namespace"
)

// Request selects one chart.
type Request struct {
	Scope     string `json:"scope"`
	Kind      string `json:"kind,omitempty"` // workload kind
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
	Metric    string `json:"metric"` // cpu, memory, network, disk, restarts
	Range     string `json:"range"`  // 1h, 6h, 24h
	// Fresh skips the short-lived cache (the page's Refresh button).
	Fresh bool `json:"-"`
}

// Point is one sample: Unix seconds and value.
type Point [2]float64

// Series is one line of a chart.
type Series struct {
	Name   string  `json:"name"`
	Kind   string  `json:"kind,omitempty"` // "", "request", "limit" or "capacity": drawn as a reference line
	Points []Point `json:"points"`
}

// Chart is what the UI draws.
type Chart struct {
	Metric string   `json:"metric"`
	Title  string   `json:"title"`
	Unit   string   `json:"unit"` // cores, bytes, bytesPerSec, percent, count
	Range  string   `json:"range"`
	Step   int      `json:"step"` // seconds between points
	Series []Series `json:"series"`
	// Source names where the data came from: "prometheus".
	Source string `json:"source"`
	// Target is the Prometheus service used (namespace/service:port).
	Target string `json:"target,omitempty"`
	// Note explains an empty chart, for example that kube-state-metrics is
	// missing so there are no request and limit lines.
	Note string `json:"note,omitempty"`
}

// Status says whether charts are available for the current cluster.
type Status struct {
	Available bool   `json:"available"`
	Target    string `json:"target,omitempty"`
	// Configured is true when the person chose the Prometheus service.
	Configured bool   `json:"configured,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// ErrNoPrometheus means no Prometheus was found (or the configured one does
// not answer). The message says what to do.
var ErrNoPrometheus = errors.New("no Prometheus found in this cluster")

// ErrBadRequest marks a request the engine refuses to turn into a query.
var ErrBadRequest = errors.New("bad metrics request")
