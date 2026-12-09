package live

import (
	"context"
	"reflect"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDebounceBatchesKinds(t *testing.T) {
	h := newHub(20*time.Millisecond, nil)
	ch, cancel := h.Subscribe()
	defer cancel()
	h.mark(KindPods)
	h.mark(KindEvents)
	h.mark(KindPods)
	select {
	case c := <-ch:
		if want := []string{KindEvents, KindPods}; !reflect.DeepEqual(c.Kinds, want) {
			t.Fatalf("kinds = %v, want %v", c.Kinds, want)
		}
	case <-time.After(time.Second):
		t.Fatal("no change delivered")
	}
}

func TestInformerReportsPodUpdates(t *testing.T) {
	cs := fake.NewSimpleClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "p", ResourceVersion: "1"}})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h := Start(ctx, cs, nil)
	ch, cancel := h.Subscribe()
	defer cancel()

	// Give the informer time to finish its initial list; that list must not
	// produce a notification.
	time.Sleep(300 * time.Millisecond)
	p, _ := cs.CoreV1().Pods("a").Get(ctx, "p", metav1.GetOptions{})
	p.ResourceVersion = "2"
	p.Status.Phase = corev1.PodFailed
	if _, err := cs.CoreV1().Pods("a").Update(ctx, p, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-ch:
		if !reflect.DeepEqual(c.Kinds, []string{KindPods}) {
			t.Fatalf("kinds = %v", c.Kinds)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change delivered for pod update")
	}
}
