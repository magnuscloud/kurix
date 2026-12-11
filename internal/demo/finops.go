package demo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/inspect"
)

// karpenterNode makes a worker a Karpenter-provisioned node of a NodePool.
func karpenterNode(n *corev1.Node, pool, capacity string) *corev1.Node {
	delete(n.Labels, "eks.amazonaws.com/nodegroup")
	delete(n.Labels, "eks.amazonaws.com/capacityType")
	n.Labels["karpenter.sh/nodepool"] = pool
	n.Labels["karpenter.sh/capacity-type"] = capacity
	n.Labels["karpenter.sh/registered"] = "true"
	return n
}

// spotNode makes a worker a Spot node of the batch-spot NodePool.
func spotNode(n *corev1.Node) *corev1.Node { return karpenterNode(n, "batch-spot", "spot") }

// nodePools are the demo's Karpenter NodePool objects (what kubectl get
// nodepool would show), for the FinOps advice.
func nodePools(_ context.Context, name string) (map[string]any, error) {
	req := func(key string, vals ...any) map[string]any {
		return map[string]any{"key": key, "operator": "In", "values": vals}
	}
	switch name {
	case "apps":
		return map[string]any{"spec": map[string]any{
			"disruption": map[string]any{"consolidationPolicy": "WhenEmpty", "consolidateAfter": "30m"},
			"template":   map[string]any{"spec": map[string]any{"requirements": []any{req("karpenter.sh/capacity-type", "on-demand"), req("kubernetes.io/arch", "amd64")}}},
			"limits":     map[string]any{"cpu": "64"},
		}}, nil
	case "batch-spot":
		return map[string]any{"spec": map[string]any{
			"disruption": map[string]any{"consolidationPolicy": "WhenEmptyOrUnderutilized", "consolidateAfter": "1m"},
			"template":   map[string]any{"spec": map[string]any{"requirements": []any{req("karpenter.sh/capacity-type", "spot"), req("kubernetes.io/arch", "amd64")}}},
		}}, nil
	}
	return nil, errors.New("not found")
}

// finopsNodes adds three workers provisioned by Karpenter's "apps"
// NodePool, so the pool has room to consolidate.
func finopsNodes(created metav1.Time) []runtime.Object {
	var out []runtime.Object
	for _, name := range []string{"ip-10-0-2-23", "ip-10-0-3-32", "ip-10-0-3-33"} {
		n := karpenterNode(node(name, "worker", true, created), "apps", "on-demand")
		if name != "ip-10-0-2-23" {
			n.Labels["topology.kubernetes.io/zone"] = "us-east-1b"
		}
		out = append(out, n)
	}
	return out
}

// profile is how much a demo workload really uses (per pod), against what
// it asks for.
type profile struct {
	cpuReq, memReq string
	cpuAvg, cpuP95 float64 // cores
	memAvg, memP95 float64 // MiB
}

type fapp struct {
	ns, name, kind string
	replicas       int32
	nodes          []string // one per replica
	pvc            string
	p              profile
}

var finopsApps = []fapp{
	{"shop-prod", "checkout-api", "Deployment", 3, []string{"ip-10-0-3-33", "ip-10-0-2-23", "ip-10-0-3-32"}, "", profile{"500m", "1Gi", 0.12, 0.19, 380, 450}},
	{"shop-prod", "catalog-service", "Deployment", 2, []string{"ip-10-0-2-23", "ip-10-0-3-32"}, "", profile{"200m", "512Mi", 0.09, 0.13, 300, 360}},
	{"shop-prod", "cart-cache", "Deployment", 2, []string{"ip-10-0-2-23", "ip-10-0-3-32"}, "", profile{"200m", "512Mi", 0.06, 0.09, 250, 300}},
	{"shop-prod", "search-indexer", "StatefulSet", 1, []string{"ip-10-0-2-23"}, "search-index-data", profile{"800m", "3Gi", 0.60, 0.70, 2200, 2600}},
	{"data", "etl-scheduler", "Deployment", 1, []string{"ip-10-0-3-33"}, "", profile{"200m", "3Gi", 0.025, 0.05, 900, 1100}},
	{"data", "metrics-aggregator", "Deployment", 2, []string{"ip-10-0-2-23", "ip-10-0-3-32"}, "", profile{"200m", "1Gi", 0.10, 0.15, 600, 700}},
	{"data", "warehouse-db", "StatefulSet", 1, []string{"ip-10-0-2-23"}, "warehouse-db-data", profile{"500m", "4Gi", 0.38, 0.45, 3100, 3400}},
	{"dev-sandbox", "legacy-report-viewer", "Deployment", 2, []string{"ip-10-0-3-33", "ip-10-0-3-32"}, "", profile{"150m", "512Mi", 0.002, 0.004, 90, 100}},
	{"dev-sandbox", "demo-env-api", "Deployment", 1, []string{"ip-10-0-3-33"}, "", profile{"250m", "256Mi", 0.003, 0.005, 60, 70}},
}

func tr(b bool) *bool { return &b }

// finopsObjects adds workloads with requests, volumes and load balancers for
// the FinOps pages. Some are well sized, some oversized, some idle.
func finopsObjects(now time.Time) []runtime.Object {
	var objs []runtime.Object
	created := metav1.NewTime(now.Add(-9 * 24 * time.Hour))
	claim := func(ns, name, gi, class string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: created},
			Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class,
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(gi)}}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(gi)}},
		}
	}
	for _, a := range finopsApps {
		labels := map[string]string{"app": a.name}
		container := corev1.Container{Name: a.name, Image: "example.com/" + a.name + ":1.0.0", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(a.p.cpuReq), corev1.ResourceMemory: resource.MustParse(a.p.memReq)},
			Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(a.p.memReq)},
		}}
		tmpl := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{container}}}
		if a.pvc != "" {
			tmpl.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: a.pvc}}}}
		}
		sel := &metav1.LabelSelector{MatchLabels: labels}
		owner := metav1.OwnerReference{APIVersion: "apps/v1", Kind: a.kind, Name: a.name, Controller: tr(true)}
		repl := a.replicas
		if a.kind == "Deployment" {
			objs = append(objs, &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Namespace: a.ns, Name: a.name, CreationTimestamp: created},
				Spec:       appsv1.DeploymentSpec{Replicas: &repl, Selector: sel, Template: tmpl},
				Status:     appsv1.DeploymentStatus{Replicas: repl, ReadyReplicas: repl, AvailableReplicas: repl, UpdatedReplicas: repl},
			})
			rs := a.name + "-6b7d9c"
			objs = append(objs, &appsv1.ReplicaSet{
				ObjectMeta: metav1.ObjectMeta{Namespace: a.ns, Name: rs, CreationTimestamp: created, OwnerReferences: []metav1.OwnerReference{owner}},
				Spec:       appsv1.ReplicaSetSpec{Replicas: &repl, Selector: sel, Template: tmpl},
				Status:     appsv1.ReplicaSetStatus{Replicas: repl, ReadyReplicas: repl},
			})
			owner = metav1.OwnerReference{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs, Controller: tr(true)}
		} else {
			objs = append(objs, &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Namespace: a.ns, Name: a.name, CreationTimestamp: created},
				Spec:       appsv1.StatefulSetSpec{Replicas: &repl, Selector: sel, Template: tmpl},
				Status:     appsv1.StatefulSetStatus{Replicas: repl, ReadyReplicas: repl},
			})
		}
		for i := int32(0); i < a.replicas; i++ {
			name := fmt.Sprintf("%s-%c%c%c%c%c", a.name, 'a'+rune(i), 'k', 'x', 'p', 'q')
			if a.kind == "StatefulSet" {
				name = fmt.Sprintf("%s-%d", a.name, i)
			}
			p := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Namespace: a.ns, Name: name, Labels: labels, CreationTimestamp: created, OwnerReferences: []metav1.OwnerReference{owner}},
				Spec:       *tmpl.Spec.DeepCopy(),
				Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.244.2.9", ContainerStatuses: []corev1.ContainerStatus{
					{Name: a.name, Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
			}
			p.Spec.NodeName = a.nodes[int(i)%len(a.nodes)]
			objs = append(objs, p)
		}
		if a.pvc != "" {
			size := "100Gi"
			if a.name == "warehouse-db" {
				size = "200Gi"
			}
			objs = append(objs, claim(a.ns, a.pvc, size, "gp3"))
		}
	}
	// Two volumes nothing mounts.
	objs = append(objs, claim("dev-sandbox", "old-uploads", "100Gi", "gp3"), claim("dev-sandbox", "tmp-scratch", "50Gi", "gp2"))
	// A load balancer with backends and one without.
	lb := func(ns, name string) *corev1.Service {
		return &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: created},
			Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: map[string]string{"app": name},
				Ports: []corev1.ServicePort{{Port: 80}}},
		}
	}
	objs = append(objs, lb("shop-prod", "checkout-api"), lb("dev-sandbox", "legacy-report-viewer-lb"))
	objs = append(objs, endpointSlice("shop-prod", "checkout-api", 3, 0, 80), endpointSlice("dev-sandbox", "legacy-report-viewer-lb", 0, 0, 80))
	return objs
}

// demoUsage is the demo cluster's measured usage: each demo workload
// follows its profile, everything else idles at a small steady level.
type demoUsage struct{ cs kubernetes.Interface }

func (d demoUsage) Usage(ctx context.Context) (*finops.Usage, error) {
	pods, err := d.cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	byName := map[string]profile{}
	for _, a := range finopsApps {
		byName[a.ns+"/"+a.name] = a.p
	}
	u := &finops.Usage{Source: "prometheus", Window: 24 * time.Hour, Confidence: "High", Pods: map[string]finops.PodUsage{}}
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodRunning || p.Spec.NodeName == "" {
			continue
		}
		pr := profile{cpuAvg: 0.02, cpuP95: 0.04, memAvg: 90, memP95: 110}
		if c := p.OwnerReferences; len(c) > 0 {
			name := c[0].Name
			if i := strings.LastIndex(name, "-"); c[0].Kind == "ReplicaSet" && i > 0 {
				name = name[:i]
			}
			if x, ok := byName[p.Namespace+"/"+name]; ok {
				pr = x
			}
		}
		u.Pods[p.Namespace+"/"+p.Name] = finops.PodUsage{CPUAvg: pr.cpuAvg, CPUP95: pr.cpuP95, MemAvg: pr.memAvg * (1 << 20), MemP95: pr.memP95 * (1 << 20)}
	}
	return u, nil
}

// Prices keep the demo offline: the built-in reference table only.
func Prices() *finops.PriceBook { return &finops.PriceBook{Offline: true} }

var _ = inspect.New
var _ discoveryv1.EndpointSlice
