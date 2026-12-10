package demo

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"time"

	"github.com/magnuscloud/kurix/internal/metrics"
)

// Charts returns the demo cluster's history charts: believable curves made
// up from the query itself, so they are the same on every run. The OOM demo
// pod's memory climbs to its limit and falls back (the restart); the
// others breathe around a steady level.
func Charts() *metrics.Service {
	return metrics.NewFixed(demoProm{}, "monitoring/prometheus-server:80")
}

type demoProm struct{}

func seed(s string) float64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return float64(h.Sum32()%1000) / 1000
}

func has(e string, subs ...string) bool {
	for _, s := range subs {
		if strings.Contains(e, s) {
			return true
		}
	}
	return false
}

func (demoProm) QueryRange(_ context.Context, expr string, start, end time.Time, step time.Duration) ([]metrics.Result, error) {
	oom := strings.Contains(expr, "notification-worker")
	var lines []struct {
		labels map[string]string
		f      func(i, n int) float64
	}
	add := func(labels map[string]string, f func(i, n int) float64) {
		lines = append(lines, struct {
			labels map[string]string
			f      func(i, n int) float64
		}{labels, f})
	}
	wave := func(base, amp, sd float64) func(i, n int) float64 {
		return func(i, n int) float64 {
			x := float64(i) / float64(n)
			return base * (1 + amp*math.Sin(x*14+sd*6) + 0.05*math.Sin(x*90+sd*3))
		}
	}
	sd := seed(expr)
	switch {
	case has(expr, "kube_pod_container_resource_requests"):
		v := 0.25
		if has(expr, `"memory"`) {
			v = 256 << 20
		}
		add(nil, func(int, int) float64 { return v })
	case has(expr, "kube_pod_container_resource_limits"):
		v := 0.5
		if has(expr, `"memory"`) {
			v = 512 << 20
		}
		add(nil, func(int, int) float64 { return v })
	case has(expr, "vector(100)"):
		add(nil, func(int, int) float64 { return 100 })
	case has(expr, "node_cpu_seconds_total"):
		add(nil, wave(38, 0.3, sd))
	case has(expr, "node_memory_MemTotal_bytes") && !has(expr, "MemAvailable"):
		add(nil, func(int, int) float64 { return 16 << 30 })
	case has(expr, "node_memory"):
		add(nil, wave(9<<30, 0.06, sd))
	case has(expr, "node_filesystem_size_bytes") && !has(expr, "avail"):
		add(nil, func(int, int) float64 { return 100 << 30 })
	case has(expr, "node_filesystem"):
		add(nil, func(i, n int) float64 { return float64(41<<30) + float64(i)/float64(n)*float64(2<<30) })
	case has(expr, "_receive_bytes_total", "_transmit_bytes_total"):
		add(nil, wave(180e3*(0.5+sd), 0.5, sd))
	case has(expr, "restarts_total"):
		if oom {
			add(map[string]string{"pod": "notification-worker-7d9f8c4-akxpu"}, func(i, n int) float64 { return float64(1 + 4*i/n) })
		} else {
			add(map[string]string{"pod": "demo-pod"}, func(int, int) float64 { return 0 })
		}
	case has(expr, "container_memory_working_set_bytes"):
		if oom {
			// Climbs to the 512 MiB limit, is killed, starts again.
			saw := func(i, n int) float64 {
				x := math.Mod(float64(i)/float64(n)*3.2, 1)
				return (200 + 312*x) * (1 << 20)
			}
			add(map[string]string{"pod": "notification-worker-7d9f8c4-akxpu", "container": "notification-worker"}, saw)
		} else {
			add(map[string]string{"pod": "demo-pod", "container": "app"}, wave(180<<20, 0.05, sd))
		}
	default: // container_cpu_usage_seconds_total
		if oom {
			add(map[string]string{"pod": "notification-worker-7d9f8c4-akxpu", "container": "notification-worker"}, wave(0.35, 0.3, sd))
		} else {
			add(map[string]string{"pod": "demo-pod", "container": "app"}, wave(0.12, 0.4, sd))
		}
	}
	n := int(end.Sub(start)/step) + 1
	out := make([]metrics.Result, 0, len(lines))
	for _, l := range lines {
		pts := make([]metrics.Point, n)
		for i := range pts {
			pts[i] = metrics.Point{float64(start.Add(time.Duration(i) * step).Unix()), math.Max(0, l.f(i, n))}
		}
		out = append(out, metrics.Result{Labels: l.labels, Points: pts})
	}
	return out, nil
}
