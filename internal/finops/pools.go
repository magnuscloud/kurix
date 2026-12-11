package finops

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Provisioners: what created a node.
const (
	ProvKarpenter = "karpenter"
	ProvEKSGroup  = "eks-managed"
	ProvAKSPool   = "aks-pool"
	ProvOther     = "self-managed"
)

// Pool is a Karpenter NodePool, a managed node group or an AKS node pool:
// the unit capacity is added and removed in.
type Pool struct {
	Name          string   `json:"name"`
	Provisioner   string   `json:"provisioner"`
	Nodes         int      `json:"nodes"`
	SpotNodes     int      `json:"spotNodes"`
	Monthly       float64  `json:"monthly"`
	Unallocated   float64  `json:"unallocated"`
	AvgPacking    float64  `json:"avgPacking"`
	InstanceTypes []string `json:"instanceTypes"`
	// Karpenter is what the NodePool object says, when it could be read.
	Karpenter *KarpenterPool `json:"karpenter,omitempty"`
}

// KarpenterPool is the part of a NodePool spec that decides cost.
type KarpenterPool struct {
	Found            bool     `json:"found"`
	Policy           string   `json:"consolidationPolicy,omitempty"`
	ConsolidateAfter string   `json:"consolidateAfter,omitempty"`
	Budgets          []string `json:"budgets,omitempty"`
	CapacityTypes    []string `json:"capacityTypes,omitempty"`
	Archs            []string `json:"archs,omitempty"`
	Limits           string   `json:"limits,omitempty"`
	// Blocked says why consolidation cannot happen (policy WhenEmpty,
	// a budget of zero nodes).
	Blocked string `json:"blocked,omitempty"`
}

func provisionerOf(labels map[string]string) (prov, group string) {
	for _, k := range []string{"karpenter.sh/nodepool", "karpenter.sh/provisioner-name"} {
		if v := labels[k]; v != "" {
			return ProvKarpenter, v
		}
	}
	if v := labels["eks.amazonaws.com/nodegroup"]; v != "" {
		return ProvEKSGroup, v
	}
	if v := labels["alpha.eksctl.io/nodegroup-name"]; v != "" {
		return ProvEKSGroup, v
	}
	for _, k := range []string{"kubernetes.azure.com/agentpool", "agentpool"} {
		if v := labels[k]; v != "" {
			return ProvAKSPool, v
		}
	}
	return ProvOther, ""
}

// PoolSource reads a Karpenter NodePool object by name (nil: not asked).
type PoolSource func(ctx context.Context, name string) (map[string]any, error)

func (r *run) poolSource() PoolSource {
	if f, ok := r.in.Extra("finops.nodepools").(func(context.Context, string) (map[string]any, error)); ok {
		return f
	}
	ex := r.in.Explorer()
	if ex == nil {
		return nil
	}
	return func(ctx context.Context, name string) (map[string]any, error) {
		_, obj, err := ex.Object(ctx, "nodepool", "", name)
		return obj, err
	}
}

func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// parseNodePool reads the fields that matter from a NodePool (v1 or v1beta1).
func parseNodePool(obj map[string]any) *KarpenterPool {
	k := &KarpenterPool{Found: true}
	k.Policy = str(dig(obj, "spec", "disruption", "consolidationPolicy"))
	k.ConsolidateAfter = str(dig(obj, "spec", "disruption", "consolidateAfter"))
	zero := false
	if bs, ok := dig(obj, "spec", "disruption", "budgets").([]any); ok {
		for _, b := range bs {
			bm, _ := b.(map[string]any)
			n := str(bm["nodes"])
			desc := "nodes " + n
			if s := str(bm["schedule"]); s != "" {
				desc += " on schedule " + s
			}
			if rs, ok := bm["reasons"].([]any); ok && len(rs) > 0 {
				var l []string
				for _, x := range rs {
					l = append(l, str(x))
				}
				desc += " for " + strings.Join(l, ",")
			}
			k.Budgets = append(k.Budgets, desc)
			if n == "0" && bm["schedule"] == nil {
				zero = true
			}
		}
	}
	if reqs, ok := dig(obj, "spec", "template", "spec", "requirements").([]any); ok {
		for _, rq := range reqs {
			m, _ := rq.(map[string]any)
			if str(m["operator"]) != "In" {
				continue
			}
			var vals []string
			if vs, ok := m["values"].([]any); ok {
				for _, v := range vs {
					vals = append(vals, str(v))
				}
			}
			switch str(m["key"]) {
			case "karpenter.sh/capacity-type":
				k.CapacityTypes = vals
			case "kubernetes.io/arch":
				k.Archs = vals
			}
		}
	}
	if lim, ok := dig(obj, "spec", "limits").(map[string]any); ok {
		var l []string
		for key, v := range lim {
			l = append(l, key+"="+str(v))
		}
		sort.Strings(l)
		k.Limits = strings.Join(l, ", ")
	}
	switch {
	case k.Policy == "WhenEmpty":
		k.Blocked = "its consolidation policy is WhenEmpty, so Karpenter only removes nodes that hold no workload pods"
	case zero:
		k.Blocked = "a disruption budget allows 0 nodes to be disrupted"
	}
	return k
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// loadPools builds the pool rollup and reads each Karpenter NodePool once.
func (r *run) loadPools(ctx context.Context) {
	r.pools = map[string]*Pool{}
	types := map[string]map[string]bool{}
	for _, nr := range r.nodes {
		if nr.Role != "worker" {
			continue
		}
		p := r.pools[nr.Group]
		if p == nil {
			p = &Pool{Name: nr.Group, Provisioner: nr.Provisioner, InstanceTypes: []string{}}
			r.pools[nr.Group] = p
			types[nr.Group] = map[string]bool{}
		}
		p.Nodes++
		if nr.Spot {
			p.SpotNodes++
		}
		p.Monthly += nr.Monthly
		p.Unallocated += nr.Unallocated
		p.AvgPacking += nr.PackingPct
		if nr.InstanceType != "" {
			types[nr.Group][nr.InstanceType] = true
		}
	}
	src := r.poolSource()
	for name, p := range r.pools {
		p.AvgPacking /= float64(p.Nodes)
		for t := range types[name] {
			p.InstanceTypes = append(p.InstanceTypes, t)
		}
		sort.Strings(p.InstanceTypes)
		if p.Provisioner == ProvKarpenter && src != nil {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			obj, err := src(c, name)
			cancel()
			if err == nil && obj != nil {
				p.Karpenter = parseNodePool(obj)
			} else {
				p.Karpenter = &KarpenterPool{}
			}
		}
	}
	names := make([]string, 0, len(r.pools))
	for n := range r.pools {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		r.rep.Pools = append(r.rep.Pools, *r.pools[n])
	}
}
