package finops

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/metrics"
)

// PodUsage is what one pod actually used, summed over its containers.
type PodUsage struct {
	CPUAvg, CPUP95 float64 // cores
	MemAvg, MemP95 float64 // bytes
}

// Usage is measured usage for the cluster's pods, keyed "namespace/pod".
type Usage struct {
	Source     string // prometheus or metrics-server
	Window     time.Duration
	Confidence string // High or Low
	Pods       map[string]PodUsage
}

// UsageSource measures pod usage. The demo supplies its own.
type UsageSource interface {
	Usage(ctx context.Context) (*Usage, error)
}

// ErrNoUsage means neither Prometheus nor metrics-server answered.
var ErrNoUsage = errors.New("no usage data")

const (
	usageWindow = 24 * time.Hour
	usageStep   = 5 * time.Minute
)

// Both queries are fixed strings: no request value reaches PromQL.
const (
	cpuQuery = `sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{container!="",container!="POD"}[5m]))`
	memQuery = `sum by (namespace, pod) (container_memory_working_set_bytes{container!="",container!="POD"})`
)

// promUsage reads a day of per-pod CPU and memory from Prometheus.
type promUsage struct{ svc *metrics.Service }

func (p promUsage) Usage(ctx context.Context) (*Usage, error) {
	var cpu, mem []metrics.Result
	var cerr, merr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); cpu, cerr = p.svc.Range(ctx, cpuQuery, usageWindow, usageStep) }()
	go func() { defer wg.Done(); mem, merr = p.svc.Range(ctx, memQuery, usageWindow, usageStep) }()
	wg.Wait()
	if cerr != nil {
		return nil, cerr
	}
	if merr != nil {
		return nil, merr
	}
	u := &Usage{Source: "prometheus", Window: usageWindow, Confidence: "High", Pods: map[string]PodUsage{}}
	for _, r := range cpu {
		ns, pod := r.Labels["namespace"], r.Labels["pod"]
		if ns == "" || pod == "" || len(r.Points) == 0 {
			continue
		}
		avg, p95 := stats(r.Points)
		x := u.Pods[ns+"/"+pod]
		x.CPUAvg, x.CPUP95 = avg, p95
		u.Pods[ns+"/"+pod] = x
	}
	for _, r := range mem {
		ns, pod := r.Labels["namespace"], r.Labels["pod"]
		if ns == "" || pod == "" || len(r.Points) == 0 {
			continue
		}
		avg, p95 := stats(r.Points)
		x := u.Pods[ns+"/"+pod]
		x.MemAvg, x.MemP95 = avg, p95
		u.Pods[ns+"/"+pod] = x
	}
	if len(u.Pods) == 0 {
		return nil, ErrNoUsage
	}
	return u, nil
}

// stats returns the mean and the 95th percentile (nearest rank).
func stats(pts []metrics.Point) (avg, p95 float64) {
	v := make([]float64, 0, len(pts))
	var sum float64
	for _, p := range pts {
		v = append(v, p[1])
		sum += p[1]
	}
	sort.Float64s(v)
	idx := int(float64(len(v))*0.95+0.999999) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(v) {
		idx = len(v) - 1
	}
	return sum / float64(len(v)), v[idx]
}

// metricsAPIUsage is a single reading from metrics-server: average and
// peak are the same number, so confidence is Low.
type metricsAPIUsage struct {
	in         *inspect.Inspector
	namespaces []string
}

func (m metricsAPIUsage) Usage(ctx context.Context) (*Usage, error) {
	u := &Usage{Source: "metrics-server", Window: 0, Confidence: "Low", Pods: map[string]PodUsage{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	var firstErr error
	for _, ns := range m.namespaces {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			pms, err := m.in.PodMetrics(ctx, ns)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			for _, pm := range pms {
				var x PodUsage
				for _, c := range pm.Containers {
					cpu, err1 := resource.ParseQuantity(c.CPU)
					mem, err2 := resource.ParseQuantity(c.Memory)
					if err1 == nil {
						x.CPUAvg += float64(cpu.MilliValue()) / 1000
					}
					if err2 == nil {
						x.MemAvg += float64(mem.Value())
					}
				}
				x.CPUP95, x.MemP95 = x.CPUAvg, x.MemAvg
				u.Pods[ns+"/"+pm.Name] = x
			}
		}()
	}
	wg.Wait()
	if len(u.Pods) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, ErrNoUsage
	}
	return u, nil
}

// sourceFor picks where usage comes from: a source attached to the
// inspector (the demo), else Prometheus, else metrics-server.
func sourceFor(in *inspect.Inspector, namespaces []string) []UsageSource {
	if s, ok := in.Extra("finops.usage").(UsageSource); ok {
		return []UsageSource{s}
	}
	var out []UsageSource
	if c := in.Charts(); c != nil {
		out = append(out, promUsage{c})
	}
	return append(out, metricsAPIUsage{in, namespaces})
}
