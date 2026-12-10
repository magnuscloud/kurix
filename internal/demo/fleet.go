package demo

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

// Member is one synthetic cluster of the demo fleet.
type Member struct {
	Context   string
	Account   string
	Region    string
	Clientset kubernetes.Interface
}

// Fleet is the demo's other clusters, for the multi-cluster view: a
// healthy, hardened staging cluster and a production cluster with one
// NotReady node and a public, privileged workload. The main demo cluster
// is not included.
func Fleet() []Member {
	now := time.Now()
	return []Member{
		{Context: "kurix-demo-staging", Account: "demo-staging (111111111111)", Region: "us-east-1", Clientset: fakeCluster("v1.31.2-demo", stagingObjects(now))},
		{Context: "kurix-demo-prod-eu", Account: "demo-prod (222222222222)", Region: "eu-west-1", Clientset: fakeCluster("v1.30.6-demo", prodObjects(now))},
	}
}

func fakeCluster(v string, objs []runtime.Object) kubernetes.Interface {
	cs := fake.NewSimpleClientset(objs...)
	if d, ok := cs.Discovery().(*fakediscovery.FakeDiscovery); ok {
		d.FakedServerVersion = &version.Info{GitVersion: v}
	}
	return cs
}

func hardened(s *corev1.PodSpec) {
	t, f := true, false
	uid := int64(10001)
	s.SecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: &t, RunAsUser: &uid,
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}
	c := &s.Containers[0]
	c.SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: &f, ReadOnlyRootFilesystem: &t,
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
	limits(c, "100m", "128Mi", "256Mi")
	c.ReadinessProbe = httpProbe("/ready", 8080)
	c.Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}
}

func namespace(name string, psa string) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{}}}
	if psa != "" {
		ns.Labels["pod-security.kubernetes.io/enforce"] = psa
	}
	return ns
}

func baseCluster(now time.Time, workers ...string) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	objs := []runtime.Object{namespace("kube-system", ""), namespace("default", "")}
	for _, w := range workers {
		objs = append(objs, node(w, "worker", true, ago(20*24*time.Hour)))
	}
	objs = append(objs, demoWorkload("kube-system", "coredns", "registry.k8s.io/coredns/coredns:v1.11.3", 2, ago(20*24*time.Hour), func(*corev1.PodSpec) {})...)
	objs = append(objs, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns", Labels: map[string]string{"k8s-app": "kube-dns"}},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "coredns"}, Ports: []corev1.ServicePort{{Name: "dns", Port: 53, Protocol: corev1.ProtocolUDP}}},
	})
	return objs
}

func stagingObjects(now time.Time) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	objs := baseCluster(now, "ip-10-1-1-11", "ip-10-1-1-12")
	objs = append(objs, namespace("shop", "restricted"))
	for _, app := range []string{"frontend", "orders-api", "payment-service"} {
		objs = append(objs, demoWorkload("shop", app, "example.com/"+app+":2.4.0", 2, ago(3*24*time.Hour), hardened)...)
		objs = append(objs, service("shop", app, 2))
	}
	objs = append(objs,
		netpol("shop", "default-deny-ingress", nil, nil, nil),
		netpol("shop", "allow-shop", &metav1.LabelSelector{}, nil, []networkingv1.NetworkPolicyIngressRule{{}}),
		quota("shop", "shop-quota", "8", "16Gi", "2", "4Gi"),
	)
	return objs
}

func prodObjects(now time.Time) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	objs := baseCluster(now, "ip-10-2-1-11", "ip-10-2-1-12")
	objs = append(objs, node("ip-10-2-1-13", "worker", false, ago(5*24*time.Hour)),
		event("default", "node-ip-10-2-1-13", "Node", "ip-10-2-1-13", corev1.EventTypeWarning, "NodeNotReady",
			"Node ip-10-2-1-13 status is now: NodeNotReady", "node-controller", 2, now.Add(-20*time.Minute)),
		namespace("shop", "baseline"))
	for _, app := range []string{"frontend", "orders-api"} {
		objs = append(objs, demoWorkload("shop", app, "example.com/"+app+":2.3.9", 3, ago(9*24*time.Hour), hardened)...)
		objs = append(objs, service("shop", app, 3))
	}
	t := true
	objs = append(objs, demoWorkload("shop", "log-shipper", "example.com/log-shipper:latest", 1, ago(30*24*time.Hour), func(s *corev1.PodSpec) {
		s.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: &t}
	})...)
	public := service("shop", "frontend-public", 3)
	public.Spec.Type = corev1.ServiceTypeLoadBalancer
	public.Spec.Selector = map[string]string{"app": "frontend"}
	public.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: "prod-frontend-0a1b2c.eu-west-1.elb.amazonaws.com"}}
	objs = append(objs, public)
	return objs
}

func quota(ns, name, cpu, mem, usedCPU, usedMem string) *corev1.ResourceQuota {
	hard := corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse(cpu), corev1.ResourceRequestsMemory: resource.MustParse(mem)}
	return &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.ResourceQuotaSpec{Hard: hard},
		Status: corev1.ResourceQuotaStatus{Hard: hard, Used: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse(usedCPU), corev1.ResourceRequestsMemory: resource.MustParse(usedMem)}}}
}
