package inspect

import (
	"context"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func warn(ns, kind, name, reason, msg string, count int32, ago time.Duration) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: ns, Name: name + "." + reason + "." + strings.ReplaceAll(ago.String(), ".", "")},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: name, Namespace: ns},
		Type:           corev1.EventTypeWarning, Reason: reason, Message: msg, Count: count,
		LastTimestamp: metav1.NewTime(t0.Add(-ago)),
	}
}

func owned(p *corev1.Pod, kind, name string) *corev1.Pod {
	p.OwnerReferences = []metav1.OwnerReference{{Kind: kind, Name: name}}
	return p
}

func terminated(name, reason string, code int32, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, RestartCount: restarts,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: reason, ExitCode: code}}}
}

func job(ns, name string, failed bool, cron string, created time.Time) *batchv1.Job {
	j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: metav1.NewTime(created)}}
	if cron != "" {
		j.OwnerReferences = []metav1.OwnerReference{{Kind: "CronJob", Name: cron}}
	}
	if failed {
		j.Status.Failed = 2
		j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: "Job has reached the specified backoff limit"}}
	} else {
		j.Status.Succeeded = 1
		j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	}
	return j
}

func find(h *ClusterHealth, kind, name string) *Finding {
	for i := range h.Findings {
		if h.Findings[i].Kind == kind && h.Findings[i].Name == name {
			return &h.Findings[i]
		}
	}
	return nil
}

// labWorld mirrors the AKS lab fixtures Kurix was tested against.
func labWorld() []runtime.Object {
	crash := pod("lab", "crashloop", corev1.PodRunning, terminated("app", "Error", 1, 5))
	crash.Spec.RestartPolicy = corev1.RestartPolicyAlways

	oom := pod("lab", "oom", corev1.PodRunning, corev1.ContainerStatus{Name: "stress", RestartCount: 5,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}})
	oom.Spec.Containers[0].Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("32Mi")}

	img := pod("lab", "badimage", corev1.PodPending, corev1.ContainerStatus{Name: "web", Image: "nginx:does-not-exist",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: `Back-off pulling image "nginx:does-not-exist"`}}})

	pend := pod("lab", "pending", corev1.PodPending)
	pend.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes are available: 1 Insufficient cpu."}}

	pvcPod := pod("lab", "pvc-pending", corev1.PodPending)
	pvcPod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes are available: pod has unbound immediate PersistentVolumeClaims."}}
	pvcPod.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
	sc := "does-not-exist"
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "lab", Name: "data", CreationTimestamp: metav1.NewTime(t0.Add(-10 * time.Minute))},
		Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &sc}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}
	fresh := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "lab", Name: "wffc", CreationTimestamp: metav1.NewTime(t0.Add(-time.Minute))},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}

	notReady := pod("lab", "notready", corev1.PodRunning, running("web", false, 0))

	jf1 := owned(pod("lab", "job-fail-a", corev1.PodFailed, terminated("main", "Error", 3, 0)), "Job", "job-fail")
	jf2 := owned(pod("lab", "job-fail-b", corev1.PodFailed, terminated("main", "Error", 3, 0)), "Job", "job-fail")
	jok := owned(pod("lab", "job-ok-a", corev1.PodSucceeded, terminated("main", "Completed", 0, 0)), "Job", "job-ok")

	return []runtime.Object{
		readyNode("node-a", true), crash, oom, img, pend, pvcPod, claim, fresh, notReady, jf1, jf2, jok,
		job("lab", "job-fail", true, "", t0.Add(-time.Hour)), job("lab", "job-ok", false, "", t0.Add(-time.Hour)),
		job("lab", "nightly-1", true, "nightly", t0.Add(-2*time.Hour)), job("lab", "nightly-2", false, "nightly", t0.Add(-time.Hour)),
		job("lab", "hourly-1", false, "hourly", t0.Add(-2*time.Hour)), job("lab", "hourly-2", true, "hourly", t0.Add(-time.Hour)),
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Namespace: "lab", Name: "nightly"}},
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Namespace: "lab", Name: "hourly"}, Spec: batchv1.CronJobSpec{Suspend: ptr(true)}},
		warn("lab", "Pod", "badimage", "Failed", `Failed to pull image "nginx:does-not-exist": not found`, 4, time.Minute),
		warn("lab", "Pod", "notready", "Unhealthy", "Readiness probe failed: Get \"http://10.0.0.9:8081/\": dial tcp 10.0.0.9:8081: connect: connection refused", 25, time.Minute),
		warn("lab", "PersistentVolumeClaim", "data", "ProvisioningFailed", `storageclass.storage.k8s.io "does-not-exist" not found`, 15, time.Minute),
		warn("lab", "Job", "job-fail", "BackoffLimitExceeded", "Job has reached the specified backoff limit", 1, time.Minute),
	}
}

func TestHealthExplainsLabFailures(t *testing.T) {
	in := newTestInspector(labWorld()...)
	in.now = func() time.Time { return t0 }
	h, err := in.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{ // kind/name -> substrings of the message
		"Pod/lab/crashloop":              {"CrashLoopBackOff", "keeps crashing", "exit code 1", "5 restarts"},
		"Pod/lab/oom":                    {"memory", "32Mi"},
		"Pod/lab/badimage":               {"ImagePullBackOff", `"nginx:does-not-exist"`},
		"Pod/lab/pending":                {"Unschedulable", "Insufficient cpu"},
		"Pod/lab/pvc-pending":            {"PersistentVolumeClaim data", "Pending", `"does-not-exist" not found`},
		"Pod/lab/notready":               {"readiness probe failing", "connection refused"},
		"Job/lab/job-fail":               {"Job failed", "BackoffLimitExceeded", "2 failed pods", "exit code 3"},
		"CronJob/lab/hourly":             {"latest run hourly-2", "Job failed"},
		"PersistentVolumeClaim/lab/data": {"Pending", "does-not-exist"},
	}
	for key, subs := range want {
		kind, name, _ := strings.Cut(key, "/")
		f := find(h, kind, name)
		if f == nil {
			t.Errorf("no finding for %s; findings: %+v", key, h.Findings)
			continue
		}
		for _, s := range subs {
			if !strings.Contains(f.Message, s) {
				t.Errorf("%s: message %q misses %q", key, f.Message, s)
			}
		}
	}
	if f := find(h, "Pod", "lab/badimage"); f == nil || len(f.Evidence) == 0 || !strings.Contains(f.Evidence[0], "not found") {
		t.Errorf("badimage evidence = %+v", f)
	}
	// Failed Job pods roll up into the Job; nightly's old failure is history.
	for _, n := range []string{"lab/job-fail-a", "lab/job-fail-b", "lab/job-ok-a"} {
		if find(h, "Pod", n) != nil {
			t.Errorf("%s should be covered by its Job", n)
		}
	}
	if find(h, "CronJob", "lab/nightly") != nil || find(h, "Job", "lab/nightly-1") != nil {
		t.Error("an older failed run of a CronJob whose latest run succeeded is not a finding")
	}
	if find(h, "PersistentVolumeClaim", "lab/wffc") != nil {
		t.Error("a fresh Pending claim without warnings is normal (WaitForFirstConsumer)")
	}
	if h.Jobs.Total != 6 || h.Jobs.Failed != 3 || h.Jobs.CronJobs != 2 || h.Jobs.SuspendedCronJobs != 1 {
		t.Errorf("jobs = %+v", h.Jobs)
	}
	if h.Volumes.Total != 2 || h.Volumes.Pending != 2 {
		t.Errorf("volumes = %+v", h.Volumes)
	}
	if got := podInfo(labWorld()[11].(*corev1.Pod)).Ready; got != "-" {
		t.Errorf("succeeded pod ready = %q, want -", got)
	}
}

func TestHealthWithoutNodePermission(t *testing.T) {
	cs := fake.NewSimpleClientset(pod("lab", "web", corev1.PodRunning, running("app", true, 0)))
	cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", nil)
	})
	in := New(cs, "ro", "")
	h, err := in.Health(context.Background())
	if err != nil {
		t.Fatalf("health must not fail without node access: %v", err)
	}
	if len(h.Unreadable) != 1 || h.Unreadable[0] != "nodes" || h.Pods.Total != 1 {
		t.Errorf("unreadable %v, pods %+v", h.Unreadable, h.Pods)
	}
	if f := find(h, "Permissions", ""); f == nil || f.Severity != StatusUnknown {
		t.Errorf("permission finding = %+v", f)
	}
	if find(h, "Cluster", "") != nil {
		t.Error(`"no nodes registered" must not be reported when nodes cannot be read`)
	}

	// With nothing readable at all, say so.
	none := fake.NewSimpleClientset()
	none.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "x"}, "", nil)
	})
	if _, err := New(none, "", "").Health(context.Background()); err == nil || !strings.Contains(err.Error(), "no permission") {
		t.Errorf("err = %v", err)
	}
}

func TestDeploymentFindingCarriesPodCause(t *testing.T) {
	crash := owned(pod("shop", "api-5d9f7c-x1", corev1.PodRunning, waiting("api", "CrashLoopBackOff", 4)), "ReplicaSet", "api-5d9f7c")
	crash2 := owned(pod("shop", "api-5d9f7c-x2", corev1.PodRunning, waiting("api", "CrashLoopBackOff", 4)), "ReplicaSet", "api-5d9f7c")
	lone := pod("shop", "debug", corev1.PodRunning, waiting("sh", "CrashLoopBackOff", 4))
	starting := pod("shop", "new", corev1.PodPending)
	starting.CreationTimestamp = metav1.NewTime(time.Now().Add(-10 * time.Second))
	in := newTestInspector(readyNode("n", true), crash, crash2, lone, starting, deployment("shop", "api", 2, 0),
		warn("shop", "Pod", "api-5d9f7c-x1", "BackOff", "Back-off restarting failed container", 9, time.Minute))
	h, err := in.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if find(h, "Pod", "shop/api-5d9f7c-x1") != nil || find(h, "Pod", "shop/api-5d9f7c-x2") != nil {
		t.Error("pods of an unavailable Deployment are reported inside its finding, not twice")
	}
	d := find(h, "Deployment", "shop/api")
	if d == nil || !strings.Contains(d.Message, "pod api-5d9f7c-x1 CrashLoopBackOff") || !strings.Contains(d.Message, "1 more failing pod") ||
		d.Reason != "CrashLoopBackOff" || len(d.Evidence) == 0 {
		t.Errorf("deployment finding = %+v", d)
	}
	if find(h, "Pod", "shop/debug") == nil {
		t.Error("a pod without a Deployment keeps its own finding")
	}
	if find(h, "Pod", "shop/new") != nil || h.Pods.Unhealthy != 3 {
		t.Errorf("a pod that is just starting is not unhealthy (unhealthy=%d)", h.Pods.Unhealthy)
	}
}
