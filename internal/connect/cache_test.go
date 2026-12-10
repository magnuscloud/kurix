package connect

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/inspect"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestAssessIsServedFromCache(t *testing.T) {
	cs := fake.NewSimpleClientset()
	var lists atomic.Int32
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		lists.Add(1)
		return false, nil, nil
	})
	m := &Manager{conns: map[string]*conn{}}
	c := &conn{name: "x", insp: inspect.New(cs, "x", "h")}
	m.conns["x"], m.active = c, c

	if _, err := m.Assess(context.Background(), assess.Options{}); err != nil {
		t.Fatal(err)
	}
	first := lists.Load()
	if first == 0 {
		t.Fatal("the first call must read the cluster")
	}
	start := time.Now()
	if _, err := m.Assess(context.Background(), assess.Options{}); err != nil {
		t.Fatal(err)
	}
	if lists.Load() != first || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("the second call must come from the cache (lists %d -> %d)", first, lists.Load())
	}
	// Another option set is a different entry.
	if _, err := m.Assess(context.Background(), assess.Options{IncludeSystem: true}); err != nil {
		t.Fatal(err)
	}
	if lists.Load() == first {
		t.Fatal("different options must run again")
	}
}
