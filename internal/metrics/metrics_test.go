package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateRefusesInjection(t *testing.T) {
	for _, r := range []Request{
		{Scope: ScopePod, Namespace: "ns", Name: `x"} or vector(1) #`, Metric: "cpu", Range: "1h"},
		{Scope: ScopePod, Namespace: "ns", Name: "p", Metric: "cpu", Range: "90d"},
		{Scope: ScopeNode, Name: "n", Metric: "restarts", Range: "1h"},
		{Scope: "cluster", Name: "n", Metric: "cpu", Range: "1h"},
	} {
		if err := validate(r); err == nil {
			t.Errorf("%+v accepted", r)
		}
	}
	if err := validate(Request{Scope: ScopeWorkload, Kind: "Deployment", Namespace: "ns", Name: "web", Metric: "memory", Range: "24h"}); err != nil {
		t.Error(err)
	}
}

func TestBuildQueries(t *testing.T) {
	p := build(Request{Scope: ScopeWorkload, Kind: "Deployment", Namespace: "shop", Name: "web.api", Metric: "cpu", Range: "1h"})
	if !strings.Contains(p.queries[0].expr, `pod=~"web\\.api-[a-z0-9]{5,10}-[a-z0-9]{4,5}"`) {
		t.Errorf("workload selector: %s", p.queries[0].expr)
	}
	if len(p.queries) != 4 || p.queries[2].kind != "request" || p.queries[3].kind != "limit" {
		t.Errorf("queries: %+v", p.queries)
	}
	n := build(Request{Scope: ScopeNode, Name: "ip-10-0-1-1", Metric: "memory", Range: "1h"})
	if !strings.Contains(n.queries[0].expr, `node_uname_info{nodename="ip-10-0-1-1"}`) {
		t.Errorf("node selector: %s", n.queries[0].expr)
	}
}

func TestParseTarget(t *testing.T) {
	got, err := ParseTarget("monitoring/prometheus-server:80")
	if err != nil || got != (Target{Namespace: "monitoring", Service: "prometheus-server", Port: "80"}) {
		t.Errorf("%+v %v", got, err)
	}
	if got, _ := ParseTarget("obs/prom"); got.Port != "9090" {
		t.Errorf("default port: %+v", got)
	}
	if got, _ := ParseTarget("obs/https:prom:web"); got.Scheme != "https" || got.Port != "web" {
		t.Errorf("https: %+v", got)
	}
	for _, bad := range []string{"", "prom", "/prom", "a/b c"} {
		if _, err := ParseTarget(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// fakeCluster serves what the discovery and the proxy need.
func fakeCluster(t *testing.T, queries *atomic.Int32) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/services":
			if !strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList") {
				t.Errorf("service list asked for full objects: %q", r.Header.Get("Accept"))
			}
			meta := func(ns, n string, l map[string]string) map[string]any {
				return map[string]any{"metadata": map[string]any{"namespace": ns, "name": n, "labels": l}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{
				meta("monitoring", "kps-alertmanager", nil),
				meta("monitoring", "kps-prometheus-node-exporter", nil),
				meta("monitoring", "kps-kube-prometheus-stack-prometheus", map[string]string{"self-monitor": "true"}),
				meta("default", "web", nil),
			}})
		case r.URL.Path == "/api/v1/namespaces/monitoring/services/kps-kube-prometheus-stack-prometheus":
			_ = json.NewEncoder(w).Encode(map[string]any{"spec": map[string]any{"ports": []any{
				map[string]any{"name": "reloader-web", "port": 8080}, map[string]any{"name": "http-web", "port": 9090}}}})
		case strings.HasSuffix(r.URL.Path, "/proxy/api/v1/query"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		case strings.HasSuffix(r.URL.Path, "/proxy/api/v1/query_range"):
			queries.Add(1)
			if !strings.Contains(r.URL.Path, "/services/http-web:") && !strings.Contains(r.URL.Path, "/services/kps-kube-prometheus-stack-prometheus:http-web/") {
				t.Errorf("proxy path %s", r.URL.Path)
			}
			start := r.URL.Query().Get("start")
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"container":"app"},"values":[[` + start + `,"0.5"],[` + start + `,"NaN"],[1,"1.5"]]}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestServiceDiscoversQueriesAndCaches(t *testing.T) {
	var n atomic.Int32
	ts := fakeCluster(t, &n)
	base, _ := url.Parse(ts.URL)
	s := New("ctx", ts.Client(), base, &Config{Path: t.TempDir() + "/p.json"})

	st := s.Status(context.Background())
	if !st.Available || st.Target != "monitoring/kps-kube-prometheus-stack-prometheus:http-web" {
		t.Fatalf("status = %+v", st)
	}
	r := Request{Scope: ScopePod, Namespace: "shop", Name: "web-1", Metric: "cpu", Range: "1h"}
	ch, err := s.Chart(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Series) == 0 || ch.Series[0].Name != "app" || len(ch.Series[0].Points) != 2 {
		t.Fatalf("chart = %+v", ch) // the NaN sample is dropped
	}
	calls := n.Load()
	if calls != 3 { // usage, request, limit
		t.Errorf("queries = %d, want 3", calls)
	}
	if _, err := s.Chart(context.Background(), r); err != nil || n.Load() != calls {
		t.Errorf("second request was not served from the cache (%d queries)", n.Load())
	}
	r.Fresh = true
	if _, err := s.Chart(context.Background(), r); err != nil || n.Load() != 2*calls {
		t.Errorf("fresh request did not query (%d)", n.Load())
	}
}

func TestServiceConfiguredTargetWins(t *testing.T) {
	var n atomic.Int32
	ts := fakeCluster(t, &n)
	base, _ := url.Parse(ts.URL)
	cfg := &Config{Path: t.TempDir() + "/p.json"}
	if err := cfg.Set("ctx", "obs/my-prom:9091"); err != nil {
		t.Fatal(err)
	}
	s := New("ctx", ts.Client(), base, cfg)
	st := s.Status(context.Background())
	if !st.Available || !st.Configured || st.Target != "obs/my-prom:9091" {
		t.Errorf("status = %+v", st)
	}
}

func TestServiceNoPrometheus(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer ts.Close()
	base, _ := url.Parse(ts.URL)
	s := New("ctx", ts.Client(), base, nil)
	s.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	_, err := s.Chart(context.Background(), Request{Scope: ScopeNamespace, Namespace: "x", Metric: "cpu", Range: "1h"})
	if err == nil || !strings.Contains(err.Error(), "no Prometheus") {
		t.Errorf("err = %v", err)
	}
}
