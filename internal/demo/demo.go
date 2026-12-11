// Package demo provides an in-memory sample cluster so Kurix can be
// demonstrated, developed and smoke-tested without access to a real cluster.
//
// The data is synthetic and illustrative. It deliberately contains common
// failure modes (CrashLoopBackOff, ImagePullBackOff, Pending, OOMKilled, node
// pressure) so every view has something to show.
package demo

import (
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

// ContextName is reported as the kubeconfig context in demo mode.
const ContextName = "kurix-demo"

// Clientset returns a fake clientset populated with the sample cluster.
func Clientset() kubernetes.Interface {
	now := time.Now()
	cs := fake.NewSimpleClientset(objects(now)...)
	if d, ok := cs.Discovery().(*fakediscovery.FakeDiscovery); ok {
		d.FakedServerVersion = &version.Info{GitVersion: "v1.31.2-demo"}
	}
	return cs
}

func objects(now time.Time) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	day := 24 * time.Hour
	var objs []runtime.Object

	// Nodes: three workers, one under memory pressure, one control plane.
	objs = append(objs,
		node("ip-10-0-1-11", "control-plane", true, ago(40*day)),
		node("ip-10-0-2-21", "worker", true, ago(40*day)),
		spotNode(node("ip-10-0-2-22", "worker", true, ago(12*day), corev1.NodeMemoryPressure)),
		node("ip-10-0-3-31", "worker", false, ago(3*day)),
	)
	objs = append(objs, finopsNodes(ago(20*day))...)

	type app struct {
		ns, name, image string
		replicas        int32
		failure         string // "", CrashLoopBackOff, ImagePullBackOff, Pending, OOMKilled
	}
	apps := []app{
		{"kube-system", "coredns", "registry.k8s.io/coredns/coredns:v1.11.3", 2, ""},
		{"kube-system", "metrics-server", "registry.k8s.io/metrics-server/metrics-server:v0.7.2", 1, ""},
		{"application-dev", "payment-service", "example.com/payment-service:2.4.1", 2, "CrashLoopBackOff"},
		{"application-dev", "orders-api", "example.com/orders-api:1.9.0", 3, ""},
		{"application-dev", "notification-worker", "example.com/notification-worker:0.8.3", 1, "OOMKilled"},
		{"application-dev", "frontend", "example.com/frontend:3.2.0", 2, ""},
		{"platform", "ingress-nginx-controller", "registry.k8s.io/ingress-nginx/controller:v1.11.3", 2, ""},
		{"platform", "report-generator", "example.com/report-generator:latset", 1, "ImagePullBackOff"},
		{"analytics", "spark-driver", "example.com/spark:3.5.1", 1, "Pending"},
		{"application-dev", "checkout-service", "example.com/checkout-service:1.2.0", 1, "CreateContainerConfigError"},
	}
	workers := []string{"ip-10-0-2-21", "ip-10-0-2-22"}
	for ai, a := range apps {
		available := a.replicas
		if a.failure != "" {
			available = 0
			if a.replicas > 1 {
				available = a.replicas - 1
			}
		}
		d := deployment(a.ns, a.name, a.image, a.replicas, available, ago(time.Duration(5+ai)*day))
		rsName := fmt.Sprintf("%s-7d9f8c%d", a.name, ai)
		sc := scenarios[a.name]
		if sc.change != nil {
			sc.change(&d.Spec.Template.Spec)
		}
		rev := int64(1)
		if sc.revision > 0 {
			rev = sc.revision
		}
		d.Annotations = map[string]string{"deployment.kubernetes.io/revision": fmt.Sprint(rev)}
		objs = append(objs, d, replicaSet(d, rsName, rev, a.replicas, available, ago(time.Duration(2+ai)*time.Hour)))
		if sc.change != nil {
			// The revision before the change, scaled down by the rollout.
			prev := deployment(a.ns, a.name, a.image, a.replicas, a.replicas, d.CreationTimestamp)
			if sc.previous != nil {
				sc.previous(&prev.Spec.Template.Spec)
			}
			objs = append(objs, replicaSet(prev, fmt.Sprintf("%s-5c4b7a%d", a.name, ai), rev-1, 0, 0, ago(3*day)))
		}
		objs = append(objs, service(a.ns, a.name, available))
		for i := int32(0); i < a.replicas; i++ {
			name := fmt.Sprintf("%s-7d9f8c%d-%c%c%c%c%c", a.name, ai, 'a'+rune(i), 'k', 'x', 'p', 'q'+rune(ai%5))
			fail := ""
			if a.failure != "" && i == 0 {
				fail = a.failure
			}
			p := pod(a.ns, name, a.name, a.image, workers[(ai+int(i))%len(workers)], fail, ago(time.Duration(2+ai)*time.Hour))
			p.Spec = *d.Spec.Template.Spec.DeepCopy()
			if fail != "Pending" {
				p.Spec.NodeName = workers[(ai+int(i))%len(workers)]
			}
			p.Labels = map[string]string{"app": a.name}
			objs = append(objs, p)
			if fail != "" {
				objs = append(objs, failureEvents(a.ns, name, a.image, fail, now)...)
			}
		}
	}

	objs = append(objs, extraObjects(now)...)
	objs = append(objs, assessObjects(now)...)
	objs = append(objs, nsObjects()...)
	objs = append(objs, finopsObjects(now)...)
	objs = append(objs,
		event("kube-system", "node-ip-10-0-3-31", "Node", "ip-10-0-3-31", corev1.EventTypeWarning, "NodeNotReady",
			"Node ip-10-0-3-31 status is now: NodeNotReady", "node-controller", 3, now.Add(-14*time.Minute)),
		event("kube-system", "node-ip-10-0-2-22", "Node", "ip-10-0-2-22", corev1.EventTypeWarning, "EvictionThresholdMet",
			"Attempting to reclaim memory", "kubelet", 6, now.Add(-9*time.Minute)),
		event("application-dev", "orders-api-scaled", "Deployment", "orders-api", corev1.EventTypeNormal, "ScalingReplicaSet",
			"Scaled up replica set orders-api-7d9f8c3 to 3", "deployment-controller", 1, now.Add(-2*time.Hour)),
	)
	return objs
}

func node(name, role string, ready bool, created metav1.Time, pressure ...corev1.NodeConditionType) *corev1.Node {
	status := corev1.ConditionTrue
	if !ready {
		status = corev1.ConditionUnknown
	}
	n := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			CreationTimestamp: created,
			Labels: map[string]string{
				"node-role.kubernetes.io/" + role:  "",
				"kubernetes.io/os":                 "linux",
				"topology.kubernetes.io/zone":      "us-east-1a",
				"topology.kubernetes.io/region":    "us-east-1",
				"node.kubernetes.io/instance-type": "m5.xlarge",
				"kubernetes.io/arch":               "amd64",
			},
		},
		Spec: corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-0" + fmt.Sprintf("%x", len(name)*7919+int(name[len(name)-1]))},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}},
			Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0." + name[6:7] + "." + name[len(name)-2:]}},
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.31.2", OSImage: "Amazon Linux 2023"},
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("16Gi"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("3920m"),
				corev1.ResourceMemory: resource.MustParse("15104Mi"),
			},
		},
	}
	if role == "worker" {
		n.Labels["eks.amazonaws.com/nodegroup"] = "ng-general"
		n.Labels["eks.amazonaws.com/capacityType"] = "ON_DEMAND"
	}
	for _, p := range pressure {
		n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: p, Status: corev1.ConditionTrue})
	}
	return n
}

func deployment(ns, name, image string, replicas, available int32, created metav1.Time) *appsv1.Deployment {
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: created},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: name, Image: image}}},
			},
		},
		Status: appsv1.DeploymentStatus{
			Replicas: replicas, UpdatedReplicas: replicas, ReadyReplicas: available, AvailableReplicas: available,
		},
	}
	if available < replicas {
		d.Status.Conditions = []appsv1.DeploymentCondition{{
			Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse,
			Message: "Deployment does not have minimum availability.",
		}}
	}
	return d
}

func pod(ns, name, app, image, nodeName, failure string, created metav1.Time) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: ns, Name: name, CreationTimestamp: created,
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: name[:len(name)-6]}},
		},
		Spec:   corev1.PodSpec{NodeName: nodeName, Containers: []corev1.Container{{Name: app, Image: image}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.244.1.17"},
	}
	cs := corev1.ContainerStatus{Name: app, Image: image, Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	switch failure {
	case "CrashLoopBackOff":
		cs.Ready = false
		cs.RestartCount = 14
		cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
		cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1}}
	case "OOMKilled":
		cs.Ready = false
		cs.RestartCount = 6
		cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
		cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}
	case "ImagePullBackOff":
		p.Status.Phase = corev1.PodPending
		cs.Ready = false
		cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}
	case "CreateContainerConfigError":
		p.Status.Phase = corev1.PodPending
		cs.Ready = false
		cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CreateContainerConfigError",
			Message: "couldn't find key password in Secret application-dev/checkout-db"}}
	case "Pending":
		p.Spec.NodeName = ""
		p.Status = corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
			Message: "0/4 nodes are available: 1 node(s) were not ready, 3 Insufficient memory.",
		}}}
		return p
	}
	p.Status.ContainerStatuses = []corev1.ContainerStatus{cs}
	return p
}

func failureEvents(ns, podName, image, failure string, now time.Time) []runtime.Object {
	switch failure {
	case "CrashLoopBackOff":
		return []runtime.Object{event(ns, podName+".backoff", "Pod", podName, corev1.EventTypeWarning, "BackOff",
			"Back-off restarting failed container", "kubelet", 58, now.Add(-1*time.Minute))}
	case "OOMKilled":
		return []runtime.Object{event(ns, podName+".oom", "Pod", podName, corev1.EventTypeWarning, "BackOff",
			"Back-off restarting failed container (last state: OOMKilled, exit code 137)", "kubelet", 21, now.Add(-4*time.Minute))}
	case "ImagePullBackOff":
		return []runtime.Object{event(ns, podName+".pull", "Pod", podName, corev1.EventTypeWarning, "Failed",
			fmt.Sprintf("Failed to pull image %q: manifest unknown", image), "kubelet", 33, now.Add(-2*time.Minute))}
	case "CreateContainerConfigError":
		return []runtime.Object{event(ns, podName+".config", "Pod", podName, corev1.EventTypeWarning, "Failed",
			"Error: couldn't find key password in Secret application-dev/checkout-db", "kubelet", 17, now.Add(-90*time.Second))}
	case "Pending":
		return []runtime.Object{event(ns, podName+".sched", "Pod", podName, corev1.EventTypeWarning, "FailedScheduling",
			"0/4 nodes are available: 1 node(s) were not ready, 3 Insufficient memory.", "default-scheduler", 12, now.Add(-30*time.Second))}
	}
	return nil
}

func event(ns, name, kind, obj, typ, reason, msg, source string, count int32, last time.Time) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: ns, Name: name},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: obj, Namespace: ns},
		Type:           typ, Reason: reason, Message: msg, Count: count,
		Source:        corev1.EventSource{Component: source},
		LastTimestamp: metav1.NewTime(last),
	}
}
