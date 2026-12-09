package inspect

import (
	"context"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func ptr[T any](v T) *T { return &v }

func readyNode(name string, ready bool, pressure ...corev1.NodeConditionType) *corev1.Node {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	n := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"node-role.kubernetes.io/control-plane": ""}},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: st}}},
	}
	for _, p := range pressure {
		n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: p, Status: corev1.ConditionTrue})
	}
	return n
}

func pod(ns, name string, phase corev1.PodPhase, cs ...corev1.ContainerStatus) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status:     corev1.PodStatus{Phase: phase, ContainerStatuses: cs},
	}
	for _, c := range cs {
		p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: c.Name})
	}
	if len(cs) == 0 {
		p.Spec.Containers = []corev1.Container{{Name: "app"}}
	}
	return p
}

func running(name string, ready bool, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, Ready: ready, RestartCount: restarts,
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
}

func waiting(name, reason string, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, RestartCount: restarts,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
}

func deployment(ns, name string, desired, available int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: appsv1.DeploymentSpec{Replicas: ptr(desired), Template: corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}}}},
		Status: appsv1.DeploymentStatus{AvailableReplicas: available, ReadyReplicas: available, UpdatedReplicas: desired},
	}
}

func newTestInspector(objs ...runtime.Object) *Inspector {
	in := New(fake.NewSimpleClientset(objs...), "test", "https://example")
	in.now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	return in
}

func TestPodClassification(t *testing.T) {
	cases := []struct {
		name   string
		pod    *corev1.Pod
		status Status
		reason string
	}{
		{"healthy", pod("a", "ok", corev1.PodRunning, running("app", true, 0)), StatusHealthy, ""},
		{"crashloop", pod("a", "crash", corev1.PodRunning, waiting("app", "CrashLoopBackOff", 7)), StatusCritical, "CrashLoopBackOff"},
		{"imagepull", pod("a", "img", corev1.PodPending, waiting("app", "ImagePullBackOff", 0)), StatusCritical, "ImagePullBackOff"},
		{"not ready", pod("a", "nr", corev1.PodRunning, running("app", false, 0)), StatusWarning, "NotReady"},
		{"many restarts", pod("a", "flappy", corev1.PodRunning, running("app", true, 12)), StatusWarning, ""},
		{"completed job", pod("a", "job", corev1.PodSucceeded), StatusHealthy, ""},
		{"failed", pod("a", "f", corev1.PodFailed), StatusCritical, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := podInfo(tc.pod)
			if got.Status != tc.status {
				t.Errorf("status = %s, want %s", got.Status, tc.status)
			}
			if got.Reason != tc.reason {
				t.Errorf("reason = %q, want %q", got.Reason, tc.reason)
			}
		})
	}
}

func TestPendingUnschedulable(t *testing.T) {
	p := pod("a", "pending", corev1.PodPending)
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable"}}
	got := podInfo(p)
	if got.Status != StatusCritical || got.Reason != "Unschedulable" {
		t.Fatalf("got %s/%q, want Critical/Unschedulable", got.Status, got.Reason)
	}
}

func TestDeploymentClassification(t *testing.T) {
	cases := map[string]struct {
		d    *appsv1.Deployment
		want Status
	}{
		"available":   {deployment("a", "web", 3, 3), StatusHealthy},
		"degraded":    {deployment("a", "web", 3, 1), StatusWarning},
		"unavailable": {deployment("a", "web", 2, 0), StatusCritical},
		"scaled-zero": {deployment("a", "web", 0, 0), StatusHealthy},
	}
	for name, tc := range cases {
		if got := deploymentInfo(tc.d).Status; got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

func TestNodes(t *testing.T) {
	in := newTestInspector(
		readyNode("node-a", true),
		readyNode("node-b", true, corev1.NodeMemoryPressure),
		readyNode("node-c", false),
		pod("default", "p1", corev1.PodRunning, running("app", true, 0)),
	)
	nodes, err := in.Nodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Status{"node-a": StatusHealthy, "node-b": StatusWarning, "node-c": StatusCritical}
	for _, n := range nodes {
		if n.Status != want[n.Name] {
			t.Errorf("%s: status %s, want %s", n.Name, n.Status, want[n.Name])
		}
	}
	if nodes[0].PodCount != 1 {
		t.Errorf("node-a pod count = %d, want 1", nodes[0].PodCount)
	}
	if nodes[0].Roles[0] != "control-plane" {
		t.Errorf("roles = %v", nodes[0].Roles)
	}
}

func TestHealthRollup(t *testing.T) {
	in := newTestInspector(
		readyNode("node-a", true),
		pod("payments", "api-1", corev1.PodRunning, waiting("app", "CrashLoopBackOff", 9)),
		pod("payments", "api-2", corev1.PodRunning, running("app", true, 0)),
		pod("web", "fe-1", corev1.PodRunning, running("app", true, 0)),
		deployment("payments", "api", 2, 1),
		deployment("web", "fe", 1, 1),
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "payments", Name: "e1"}, Type: corev1.EventTypeWarning, Reason: "BackOff"},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "e2"}, Type: corev1.EventTypeNormal, Reason: "Scheduled"},
	)
	h, err := in.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h.Status != StatusCritical {
		t.Errorf("cluster status = %s, want Critical", h.Status)
	}
	if h.Pods.Total != 3 || h.Pods.Unhealthy != 1 || h.Pods.Restarts != 9 {
		t.Errorf("pods summary = %+v", h.Pods)
	}
	if h.Deployments.Degraded != 1 || h.Deployments.Available != 1 {
		t.Errorf("deployments summary = %+v", h.Deployments)
	}
	if h.WarningEvents != 1 {
		t.Errorf("warning events = %d, want 1", h.WarningEvents)
	}
	if len(h.Namespaces) != 2 || h.Namespaces[0].Name != "payments" || h.Namespaces[0].Status != StatusCritical || h.Namespaces[1].Status != StatusHealthy {
		t.Errorf("namespaces = %+v", h.Namespaces)
	}
	if len(h.Findings) == 0 || h.Findings[0].Severity != StatusCritical {
		t.Errorf("findings not sorted by severity: %+v", h.Findings)
	}
}

func TestEventsOrderingAndLimit(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ev := func(name string, offset time.Duration, typ string) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:    metav1.ObjectMeta{Namespace: "default", Name: name},
			Type:          typ,
			LastTimestamp: metav1.NewTime(base.Add(offset)),
		}
	}
	in := newTestInspector(ev("old", 0, "Warning"), ev("new", 2*time.Hour, "Normal"), ev("mid", time.Hour, "Warning"))

	all, err := in.Events(context.Background(), EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].LastSeen.Before(all[1].LastSeen) {
		t.Fatalf("events not newest-first: %+v", all)
	}
	warn, _ := in.Events(context.Background(), EventFilter{WarningOnly: true, Limit: 1})
	if len(warn) != 1 || warn[0].Type != "Warning" || !warn[0].LastSeen.Equal(base.Add(time.Hour)) {
		t.Fatalf("warning filter/limit wrong: %+v", warn)
	}
}
