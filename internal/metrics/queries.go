package metrics

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Metrics a scope offers, in display order.
func MetricsFor(scope string) []string {
	if scope == ScopeNode {
		return []string{"cpu", "memory", "network", "disk"}
	}
	return []string{"cpu", "memory", "network", "restarts"}
}

type rangeSpec struct {
	d    time.Duration
	step time.Duration
}

// Steps keep a chart near 120-180 points however long it covers, which is
// all the screen can show and keeps answers small over a slow tunnel.
var ranges = map[string]rangeSpec{
	"1h":  {time.Hour, 30 * time.Second},
	"6h":  {6 * time.Hour, 2 * time.Minute},
	"24h": {24 * time.Hour, 8 * time.Minute},
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,253}$`)

// query is one PromQL expression and how its lines are named.
type query struct {
	expr string
	// label names each result series from its labels; "" uses name.
	label string
	name  string
	kind  string
}

type plan struct {
	title, unit string
	queries     []query
	// noKSM notes what is missing when the reference lines are empty.
	refs bool
}

func validate(r Request) error {
	if _, ok := ranges[r.Range]; !ok {
		return fmt.Errorf("%w: range must be 1h, 6h or 24h", ErrBadRequest)
	}
	ok := false
	switch r.Scope {
	case ScopeNode:
		ok = nameRE.MatchString(r.Name) && r.Namespace == ""
	case ScopePod:
		ok = nameRE.MatchString(r.Name) && nameRE.MatchString(r.Namespace)
	case ScopeWorkload:
		ok = nameRE.MatchString(r.Name) && nameRE.MatchString(r.Namespace)
	case ScopeNamespace:
		ok = nameRE.MatchString(r.Namespace)
	}
	if !ok {
		return fmt.Errorf("%w: invalid scope or name", ErrBadRequest)
	}
	for _, m := range MetricsFor(r.Scope) {
		if m == r.Metric {
			return nil
		}
	}
	return fmt.Errorf("%w: %s has no %q chart", ErrBadRequest, r.Scope, r.Metric)
}

// podSelector is the label matcher for the containers of the requested
// pod(s), without braces.
func podSelector(r Request) string {
	ns := fmt.Sprintf(`namespace=%q`, r.Namespace)
	switch r.Scope {
	case ScopePod:
		return ns + fmt.Sprintf(`,pod=%q`, r.Name)
	case ScopeWorkload:
		return ns + fmt.Sprintf(`,pod=~%q`, workloadPods(r.Kind, r.Name))
	}
	return ns
}

// workloadPods is a regexp for the pod names a workload creates: pod names are
// the workload name plus a generated suffix.
func workloadPods(kind, name string) string {
	n := regexp.QuoteMeta(name)
	switch strings.ToLower(kind) {
	case "deployment":
		return n + `-[a-z0-9]{5,10}-[a-z0-9]{4,5}`
	case "statefulset":
		return n + `-[0-9]+`
	case "replicaset":
		return n + `-[a-z0-9]{4,5}`
	}
	return n + `-[a-z0-9]+(-[a-z0-9]+)?`
}

// build turns a request into the queries that draw it.
func build(r Request) plan {
	if r.Scope == ScopeNode {
		return buildNode(r)
	}
	sel := podSelector(r)
	byPod := r.Scope == ScopeWorkload || r.Scope == ScopeNamespace
	cont := sel + `,container!="",container!="POD"`
	switch r.Metric {
	case "cpu":
		p := plan{title: "CPU", unit: "cores", refs: true}
		if byPod {
			p.queries = []query{{expr: `topk(8, sum by (pod) (rate(container_cpu_usage_seconds_total{` + cont + `}[5m])))`, label: "pod"}}
			p.queries = append(p.queries, query{expr: `sum(rate(container_cpu_usage_seconds_total{` + cont + `}[5m]))`, name: "total"})
		} else {
			p.queries = []query{{expr: `sum by (container) (rate(container_cpu_usage_seconds_total{` + cont + `}[5m]))`, label: "container"}}
		}
		p.queries = append(p.queries, refQueries("cpu", sel)...)
		return p
	case "memory":
		p := plan{title: "Memory", unit: "bytes", refs: true}
		if byPod {
			p.queries = []query{{expr: `topk(8, sum by (pod) (container_memory_working_set_bytes{` + cont + `}))`, label: "pod"}}
			p.queries = append(p.queries, query{expr: `sum(container_memory_working_set_bytes{` + cont + `})`, name: "total"})
		} else {
			p.queries = []query{{expr: `sum by (container) (container_memory_working_set_bytes{` + cont + `})`, label: "container"}}
		}
		p.queries = append(p.queries, refQueries("memory", sel)...)
		return p
	case "network":
		return plan{title: "Network", unit: "bytesPerSec", queries: []query{
			{expr: `sum(rate(container_network_receive_bytes_total{` + sel + `}[5m]))`, name: "received"},
			{expr: `sum(rate(container_network_transmit_bytes_total{` + sel + `}[5m]))`, name: "sent"},
		}}
	default: // restarts
		q := query{expr: `sum(kube_pod_container_status_restarts_total{` + sel + `})`, name: "restarts"}
		if byPod {
			q = query{expr: `topk(8, sum by (pod) (kube_pod_container_status_restarts_total{` + sel + `}))`, label: "pod"}
		}
		return plan{title: "Restarts", unit: "count", queries: []query{q}}
	}
}

func refQueries(res, sel string) []query {
	f := func(kind, metric string) query {
		return query{expr: `sum(` + metric + `{` + sel + `,resource="` + res + `"})`, name: kind, kind: kind}
	}
	return []query{f("request", "kube_pod_container_resource_requests"), f("limit", "kube_pod_container_resource_limits")}
}

// buildNode draws a node from node-exporter, picking its series by the
// node's name through node_uname_info (node-exporter labels by IP address).
func buildNode(r Request) plan {
	on := ` and on(instance) node_uname_info{nodename=` + fmt.Sprintf("%q", r.Name) + `}`
	switch r.Metric {
	case "cpu":
		return plan{title: "CPU", unit: "percent", queries: []query{
			{expr: `100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m])` + on + `))`, name: "used"},
			{expr: `vector(100)`, name: "capacity", kind: "capacity"},
		}}
	case "memory":
		return plan{title: "Memory", unit: "bytes", queries: []query{
			{expr: `sum((node_memory_MemTotal_bytes - node_memory_MemAvailable_bytes)` + on + `)`, name: "used"},
			{expr: `sum(node_memory_MemTotal_bytes` + on + `)`, name: "capacity", kind: "capacity"},
		}}
	case "network":
		dev := `device!~"lo|veth.*|docker.*|flannel.*|cali.*|cbr.*|cni.*|lxc.*|eni.*"`
		return plan{title: "Network", unit: "bytesPerSec", queries: []query{
			{expr: `sum(rate(node_network_receive_bytes_total{` + dev + `}[5m])` + on + `)`, name: "received"},
			{expr: `sum(rate(node_network_transmit_bytes_total{` + dev + `}[5m])` + on + `)`, name: "sent"},
		}}
	default: // disk
		fs := `mountpoint="/",fstype!="rootfs"`
		return plan{title: "Disk (root filesystem)", unit: "bytes", queries: []query{
			{expr: `sum((node_filesystem_size_bytes{` + fs + `} - node_filesystem_avail_bytes{` + fs + `})` + on + `)`, name: "used"},
			{expr: `sum(node_filesystem_size_bytes{` + fs + `}` + on + `)`, name: "capacity", kind: "capacity"},
		}}
	}
}
