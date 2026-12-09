package demo

import (
	"context"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// SimulateInterval is how often the demo cluster changes state.
var SimulateInterval = 6 * time.Second

// Simulate makes the synthetic cluster change over time so live updates are
// visible in demos: the crash-looping payment-service pod restarts and
// briefly runs, a frontend pod flips between ready and not ready, and the
// matching events are updated. It only touches the in-memory fake clientset
// and returns when ctx is cancelled.
func Simulate(ctx context.Context, cs kubernetes.Interface) {
	t := time.NewTicker(SimulateInterval)
	defer t.Stop()
	rv := 1000
	step := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		step++
		rv++
		now := metav1.Now()

		// payment-service: alternates between a short-lived run and CrashLoopBackOff.
		if p := findPod(ctx, cs, "application-dev", "payment-service-", "akxps"); p != nil && len(p.Status.ContainerStatuses) == 1 {
			c := &p.Status.ContainerStatuses[0]
			if c.State.Waiting != nil {
				c.RestartCount++
				c.State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}}
			} else {
				c.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
			}
			c.Ready = false
			p.ResourceVersion = strconv.Itoa(rv)
			_, _ = cs.CoreV1().Pods(p.Namespace).UpdateStatus(ctx, p, metav1.UpdateOptions{})
			bumpEvent(ctx, cs, "application-dev", p.Name+".backoff", now, rv)
		}

		// frontend: every other tick a replica fails its readiness probe.
		if step%2 == 0 {
			if p := findPod(ctx, cs, "application-dev", "frontend-", "akxpq"); p != nil && len(p.Status.ContainerStatuses) == 1 {
				p.Status.ContainerStatuses[0].Ready = !p.Status.ContainerStatuses[0].Ready
				p.ResourceVersion = strconv.Itoa(rv)
				_, _ = cs.CoreV1().Pods(p.Namespace).UpdateStatus(ctx, p, metav1.UpdateOptions{})
			}
		}
	}
}

func findPod(ctx context.Context, cs kubernetes.Interface, ns, prefix, suffix string) *corev1.Pod {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil
	}
	for i := range pods.Items {
		n := pods.Items[i].Name
		if strings.HasPrefix(n, prefix) && strings.HasSuffix(n, suffix) {
			return &pods.Items[i]
		}
	}
	return nil
}

func bumpEvent(ctx context.Context, cs kubernetes.Interface, ns, name string, at metav1.Time, rv int) {
	e, err := cs.CoreV1().Events(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return
	}
	e.Count++
	e.LastTimestamp = at
	e.ResourceVersion = strconv.Itoa(rv)
	_, _ = cs.CoreV1().Events(ns).Update(ctx, e, metav1.UpdateOptions{})
}
