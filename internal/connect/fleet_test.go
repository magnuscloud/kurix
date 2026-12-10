package connect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// emptyCluster answers like an API server with nothing in it.
func emptyCluster(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			t.Errorf("fleet scan sent %s %s", r.Method, r.URL.Path)
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
			return
		}
		_, _ = w.Write([]byte(`{"metadata":{},"items":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFleetScansEveryContextInTheBackground(t *testing.T) {
	a := emptyCluster(t)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close() // nothing listens here any more
	dir := t.TempDir()
	user := filepath.Join(dir, "config")
	writeKubeconfig(t, user, map[string]string{"dev": a.URL, "gone": down.URL}, "dev")
	t.Setenv("KUBECONFIG", user)
	paths := onboard.PathsIn(filepath.Join(dir, "kurix"))
	if err := os.MkdirAll(paths.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	m := New(kube.Options{}, paths, nil)
	defer m.Close()
	ctx := context.Background()
	if err := m.Use(ctx, "dev"); err != nil {
		t.Fatal(err)
	}

	// A plain request refreshes only the active cluster, in the background:
	// it answers at once and a later request has the result.
	o, err := m.Fleet(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && !o.Clusters[0].Scanned; i++ {
		time.Sleep(50 * time.Millisecond)
		if o, err = m.Fleet(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	if len(o.Clusters) != 2 || o.Clusters[0].Context != "dev" || !o.Clusters[0].Active || !o.Clusters[0].Scanned || o.Clusters[1].Scanned {
		t.Fatalf("before scan: %+v", o.Clusters)
	}
	if o.Clusters[0].Error != "" {
		t.Fatalf("dev: %s", o.Clusters[0].Error)
	}

	if o, _ = m.Fleet(ctx, true); !o.Scanning {
		t.Fatal("scan should run in the background")
	}
	deadline := time.Now().Add(20 * time.Second)
	for o.Scanning && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		o, _ = m.Fleet(ctx, false)
	}
	if o.Scanning {
		t.Fatal("scan did not finish")
	}
	gone := o.Clusters[1]
	if gone.Context != "gone" || !gone.Scanned || gone.Error == "" || gone.Status != "" {
		t.Fatalf("unreachable cluster: %+v", gone)
	}
	if o.Totals.Clusters != 2 || o.Totals.Scanned != 2 || o.Totals.Unreachable != 1 {
		t.Errorf("totals = %+v", o.Totals)
	}
	if m.ContextName() != "dev" {
		t.Error("scanning must not switch the active cluster")
	}
}
