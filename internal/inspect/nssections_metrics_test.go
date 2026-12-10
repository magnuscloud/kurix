package inspect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// A protobuf-configured clientset must still read the metrics API as JSON.
func TestMetricsAskForJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			w.Header().Set("Content-Type", "application/vnd.kubernetes.protobuf")
			_, _ = w.Write([]byte("k8s\x00junk"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"p"},"containers":[{"name":"c","usage":{"cpu":"5m","memory":"1Mi"}}]}]}`))
	}))
	defer srv.Close()
	cfg := &rest.Config{Host: srv.URL}
	cfg.AcceptContentTypes = "application/vnd.kubernetes.protobuf,application/json"
	cfg.ContentType = "application/vnd.kubernetes.protobuf"
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	in := New(cs, "c", "s")
	pm, err := in.clusterMetrics(context.Background(), "ns")
	if err != nil || len(pm) != 1 || pm[0].Containers[0].CPU != "5m" {
		t.Fatalf("got %+v, %v", pm, err)
	}
	_ = corev1.Pod{}
}
