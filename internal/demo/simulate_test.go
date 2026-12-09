package demo

import (
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSimulateChangesPaymentService(t *testing.T) {
	SimulateInterval = 10 * time.Millisecond
	cs := Clientset()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	before := findPod(ctx, cs, "application-dev", "payment-service-", "akxps").Status.ContainerStatuses[0].RestartCount
	Simulate(ctx, cs)
	after := findPod(context.Background(), cs, "application-dev", "payment-service-", "akxps").Status.ContainerStatuses[0].RestartCount
	if after <= before {
		t.Fatalf("restart count did not increase: %d -> %d", before, after)
	}
	pods, _ := cs.CoreV1().Pods("application-dev").List(context.Background(), metav1.ListOptions{})
	found := false
	for _, p := range pods.Items {
		if strings.HasPrefix(p.Name, "frontend-") {
			found = true
		}
	}
	if !found {
		t.Fatal("frontend pods missing")
	}
}
