package rca

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// world is a one-Deployment cluster for rule tests.
type world struct {
	objs []runtime.Object
	logs map[string]string // container -> previous log
	pod  *corev1.Pod
	dep  *appsv1.Deployment
}

func newWorld() *world {
	one := int32(1)
	labels := map[string]string{"app": "web"}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "web", Annotations: map[string]string{revisionAnnotation: "1"}},
		Spec: appsv1.DeploymentSpec{Replicas: &one, Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "web:1"}}}}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "web-abc-1", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)),
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc"}}},
		Spec:   *dep.Spec.Template.Spec.DeepCopy(),
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pod.Spec.NodeName = "n1"
	return &world{dep: dep, pod: pod, logs: map[string]string{}}
}

func (w *world) crash(lastReason string, exit int32) *world {
	w.pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "web", Image: "web:1", RestartCount: 5,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: lastReason, ExitCode: exit}}}}
	return w
}

func (w *world) waiting(reason, msg string) *world {
	w.pod.Status.Phase = corev1.PodPending
	w.pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "web", Image: "web:1",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: msg}}}}
	return w
}

func (w *world) event(obj, reason, msg string) *world {
	kind, name := "Pod", w.pod.Name
	if obj != "" {
		kind, name = obj, w.dep.Name
	}
	if obj == "ReplicaSet" {
		name = "web-abc"
	}
	w.objs = append(w.objs, &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: reason + name},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: name, Namespace: "ns"}, Type: "Warning", Reason: reason, Message: msg, Count: 3,
		LastTimestamp: metav1.Now()})
	return w
}

func (w *world) diagnose(t *testing.T) *Report {
	t.Helper()
	two := int32(1)
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "web-abc", Annotations: map[string]string{revisionAnnotation: "1"},
		OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "web"}}},
		Spec: appsv1.ReplicaSetSpec{Replicas: &two, Template: w.dep.Spec.Template}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
	objs := append([]runtime.Object{w.dep, rs, w.pod, node}, w.objs...)
	in := inspect.New(fake.NewSimpleClientset(objs...), "test", "test").WithLogs(func(_ context.Context, r inspect.LogRequest) (string, error) {
		if r.Previous {
			return w.logs[r.Container], nil
		}
		return "", nil
	})
	r, err := Diagnose(context.Background(), in, Target{Namespace: "ns", Name: "web"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantTop(t *testing.T, r *Report, id string, conf Confidence) {
	t.Helper()
	if len(r.Causes) == 0 {
		b, _ := json.MarshalIndent(r.Evidence, "", " ")
		t.Fatalf("no cause (verdict %s); evidence %s", r.Verdict, b)
	}
	if r.Causes[0].ID != id || r.Causes[0].Confidence != conf {
		t.Fatalf("top cause %s (%s) %q; want %s (%s)", r.Causes[0].ID, r.Causes[0].Confidence, r.Causes[0].Title, id, conf)
	}
}

func TestRuleDependencyNoEndpoints(t *testing.T) {
	w := newWorld().crash("Error", 1)
	w.logs["web"] = "ERROR dial tcp 10.96.4.4:6379: connect: connection refused (redis.ns.svc:6379)\nFATAL cannot reach redis at redis.ns.svc:6379: connection refused"
	port := int32(6379)
	w.objs = append(w.objs,
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "redis"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "redis"}, Ports: []corev1.ServicePort{{Port: 6379, Protocol: "TCP"}}}},
		&discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "redis-x", Labels: map[string]string{discoveryv1.LabelServiceName: "redis"}}, Ports: []discoveryv1.EndpointPort{{Port: &port}}},
	)
	// The first line names an IP; the second the Service.
	w.logs["web"] = "FATAL cannot connect to redis.ns.svc:6379: connection refused"
	wantTop(t, w.diagnose(t), "dependency.no-endpoints", High)
}

func TestRuleDependencyExternal(t *testing.T) {
	w := newWorld().crash("Error", 1)
	w.logs["web"] = "ERROR failed to connect to api.stripe.com:443: i/o timeout"
	wantTop(t, w.diagnose(t), "dependency.unreachable", Medium)
}

func TestRuleOOMNoChange(t *testing.T) {
	w := newWorld().crash("OOMKilled", 137)
	w.pod.Spec.Containers[0].Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}
	r := w.diagnose(t)
	wantTop(t, r, "memory.limit-exceeded", High)
	if cmd := r.Causes[0].Fixes[0].Command; cmd == "" || !contains([]string{"kubectl set resources deployment/web -n ns -c web --limits=memory=256Mi"}, cmd) {
		t.Errorf("fix %q", cmd)
	}
}

func TestRuleImageAuth(t *testing.T) {
	w := newWorld().waiting("ImagePullBackOff", "Back-off pulling image").event("", "Failed", `Failed to pull image "web:1": pull access denied, repository does not exist or may require authorization: authorization failed`)
	// "does not exist" and "denied" both appear; the registry said denied.
	r := w.diagnose(t)
	if id := r.Causes[0].ID; id != "image.not-found" && id != "image.auth" {
		t.Fatalf("got %s", id)
	}
}

func TestRuleSchedulingTaint(t *testing.T) {
	w := newWorld()
	w.pod.Spec.NodeName = ""
	w.pod.Status = corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
		Message: "0/3 nodes are available: 3 node(s) had untolerated taint {dedicated: gpu}."}}}
	wantTop(t, w.diagnose(t), "scheduling.taint", High)
}

func TestRuleClaimPending(t *testing.T) {
	w := newWorld()
	w.dep.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
	w.pod.Spec.NodeName = ""
	w.pod.Status = corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
		Message: "0/3 nodes are available: pod has unbound immediate PersistentVolumeClaims."}}}
	sc := "gp3"
	w.objs = append(w.objs, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "data"}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &sc},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}})
	wantTop(t, w.diagnose(t), "storage.claim-pending", High)
}

func TestRuleReadinessProbe(t *testing.T) {
	w := newWorld()
	w.pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "web", Ready: false, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	w.event("", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503")
	wantTop(t, w.diagnose(t), "probe.readiness", Medium)
}

func TestRuleFailedCreateQuota(t *testing.T) {
	w := newWorld()
	w.pod = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "unrelated"}}
	w.event("ReplicaSet", "FailedCreate", `pods "web-abc-x" is forbidden: exceeded quota: compute, requested: limits.memory=1Gi`)
	r := w.diagnose(t)
	wantTop(t, r, "create.quota", High)
}

func TestRuleCommandNotFound(t *testing.T) {
	w := newWorld().waiting("RunContainerError", `exec: "/app/serve": stat /app/serve: no such file or directory: unknown`)
	w.pod.Status.Phase = corev1.PodRunning
	wantTop(t, w.diagnose(t), "exit.command-not-found", Medium)
}

func TestRuleEvicted(t *testing.T) {
	w := newWorld()
	w.pod.Status = corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "The node was low on resource: memory."}
	wantTop(t, w.diagnose(t), "node.evicted", High)
}

func TestRuleAppStartup(t *testing.T) {
	w := newWorld().crash("Error", 1)
	w.logs["web"] = "starting\nError: environment variable PAYMENT_API_KEY must be set\n"
	wantTop(t, w.diagnose(t), "app.startup-error", Medium)
}

func TestUnknownCrash(t *testing.T) {
	w := newWorld().crash("Error", 3)
	w.logs["web"] = "doing things\nexit\n"
	r := w.diagnose(t)
	if r.Verdict != VerdictUnknown || len(r.Causes) != 0 {
		t.Fatalf("verdict %s causes %+v", r.Verdict, r.Causes)
	}
}

// An app that retries forever with no probe looks healthy; its log does not.
func TestRunningPodRetryingDependency(t *testing.T) {
	w := newWorld()
	w.pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "web", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	w.dep.Status.AvailableReplicas, w.dep.Status.ReadyReplicas = 1, 1
	line := `psql: error: could not translate host name "db-v2.ns.svc.cluster.local" to address: Name does not resolve`
	in := func() *Report {
		rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "web-abc", Annotations: map[string]string{revisionAnnotation: "1"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "web"}}}, Spec: appsv1.ReplicaSetSpec{Template: w.dep.Spec.Template}}
		cs := fake.NewSimpleClientset(w.dep, rs, w.pod)
		ins := inspect.New(cs, "t", "t").WithLogs(func(_ context.Context, r inspect.LogRequest) (string, error) {
			if r.Previous {
				return "", nil
			}
			return line + "\n" + line + "\n" + line + "\n", nil
		})
		rep, err := Diagnose(context.Background(), ins, Target{Namespace: "ns", Name: "web"}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}()
	if in.Status != inspect.StatusWarning || len(in.Causes) == 0 || in.Causes[0].ID != "dependency.service-missing" {
		t.Fatalf("status %s causes %+v symptoms %v", in.Status, in.Causes, in.Symptoms)
	}
}

func TestOwnerAndSpecPath(t *testing.T) {
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "api"},
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "busybox"}}}}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "api-0", OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "api"}}},
		Spec: sts.Spec.Template.Spec, Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "api",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "RunContainerError", Message: `exec: "/bin/serve": stat /bin/serve: no such file or directory`}}}}}}
	oom := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "oom"}, InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "n1"},
		Type: "Warning", Reason: "OOMKilling", Message: "Memory cgroup out of memory: Killed process 1 (stress)", LastTimestamp: metav1.Now()}
	pod.Spec.NodeName = "n1"
	cs := fake.NewSimpleClientset(sts, pod, oom)
	if got := Owner(context.Background(), cs, Target{Kind: "Pod", Namespace: "ns", Name: "api-0"}); got != (Target{Kind: "StatefulSet", Namespace: "ns", Name: "api"}) {
		t.Fatalf("owner %+v", got)
	}
	in := inspect.New(cs, "t", "t").WithLogs(func(context.Context, inspect.LogRequest) (string, error) { return "", nil })
	r, err := Diagnose(context.Background(), in, Target{Kind: "Pod", Namespace: "ns", Name: "api-0"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	wantTop(t, r, "exit.command-not-found", Medium)
	if cmd := r.Causes[0].Fixes[0].Command; !contains([]string{"kubectl get statefulset/api -n ns -o jsonpath='{.spec.template.spec.containers[*].command}'"}, cmd) {
		t.Errorf("fix %q", cmd)
	}
	for _, e := range r.Evidence.Events {
		if e.Reason == "OOMKilling" {
			t.Error("another workload's node OOM event was attached")
		}
	}
}
