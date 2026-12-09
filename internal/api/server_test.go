package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/live"
)

type stubInspector struct {
	lastNS     string
	lastFilter inspect.EventFilter
	err        error
}

func (s *stubInspector) Health(context.Context) (*inspect.ClusterHealth, error) {
	return &inspect.ClusterHealth{Status: inspect.StatusHealthy}, s.err
}
func (s *stubInspector) Nodes(context.Context) ([]inspect.NodeInfo, error) {
	return []inspect.NodeInfo{{Name: "n1"}}, s.err
}
func (s *stubInspector) Pods(_ context.Context, ns string) ([]inspect.PodInfo, error) {
	s.lastNS = ns
	return []inspect.PodInfo{}, s.err
}
func (s *stubInspector) Deployments(_ context.Context, ns string) ([]inspect.DeploymentInfo, error) {
	s.lastNS = ns
	return []inspect.DeploymentInfo{}, s.err
}
func (s *stubInspector) Events(_ context.Context, f inspect.EventFilter) ([]inspect.EventInfo, error) {
	s.lastFilter = f
	return []inspect.EventInfo{}, s.err
}

func do(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestReadEndpoints(t *testing.T) {
	stub := &stubInspector{}
	h := NewServer(stub, nil, nil).Handler()
	for _, path := range []string{"/api/v1/health", "/api/v1/nodes", "/api/v1/pods", "/api/v1/deployments", "/api/v1/events", "/api/v1/info"} {
		rec := do(t, h, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("GET %s content-type = %q", path, ct)
		}
	}
}

func TestQueryParameters(t *testing.T) {
	stub := &stubInspector{}
	h := NewServer(stub, nil, nil).Handler()
	do(t, h, http.MethodGet, "/api/v1/pods?namespace=payments")
	if stub.lastNS != "payments" {
		t.Errorf("namespace not passed: %q", stub.lastNS)
	}
	do(t, h, http.MethodGet, "/api/v1/events?type=Warning&limit=5&namespace=x")
	if !stub.lastFilter.WarningOnly || stub.lastFilter.Limit != 5 || stub.lastFilter.Namespace != "x" {
		t.Errorf("event filter = %+v", stub.lastFilter)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/events?limit=abc"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad limit = %d, want 400", rec.Code)
	}
}

func TestWritesAreRejected(t *testing.T) {
	h := NewServer(&stubInspector{}, nil, nil).Handler()
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := do(t, h, m, "/api/v1/pods")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, rec.Code)
		}
	}
}

func TestEngineErrorsBecome502(t *testing.T) {
	h := NewServer(&stubInspector{err: errors.New("forbidden")}, nil, nil).Handler()
	rec := do(t, h, http.MethodGet, "/api/v1/nodes")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d", rec.Code)
	}
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "forbidden" {
		t.Errorf("body = %v", body)
	}
}

func TestUIFallback(t *testing.T) {
	ui := fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("js")},
	}
	h := NewServer(&stubInspector{}, ui, nil).Handler()
	if rec := do(t, h, http.MethodGet, "/assets/app.js"); rec.Body.String() != "js" {
		t.Errorf("asset body = %q", rec.Body.String())
	}
	if rec := do(t, h, http.MethodGet, "/pods"); rec.Body.String() != "<html>app</html>" {
		t.Errorf("SPA fallback body = %q", rec.Body.String())
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown api = %d", rec.Code)
	}
}

func TestNotConnected(t *testing.T) {
	h := NewServer(inspect.Unavailable{Reason: errors.New("no kubeconfig")}, nil, nil).Handler()
	rec := do(t, h, http.MethodGet, "/api/v1/health")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", rec.Code)
	}
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["code"] != "no_cluster" {
		t.Errorf("body = %v", body)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/info")
	var info map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info["connected"] != false || info["connectionError"] != "no kubeconfig" {
		t.Errorf("info = %v", info)
	}
}

func TestWatchStreamsChanges(t *testing.T) {
	hub := live.NewHub(10 * time.Millisecond)
	srv := httptest.NewServer(NewServer(&stubInspector{}, nil, nil).WithLive(hub).Handler())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/api/v1/watch")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type = %q", ct)
	}
	lines := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	// Wait for the connection preamble, then publish a change.
	for l := range lines {
		if l == ": connected" {
			break
		}
	}
	hub.Notify(live.KindPods)
	deadline := time.After(2 * time.Second)
	for {
		select {
		case l := <-lines:
			if l == `data: {"kinds":["pods"]}` {
				return
			}
		case <-deadline:
			t.Fatal("change not streamed")
		}
	}
}

func TestWatchWithoutLive(t *testing.T) {
	h := NewServer(&stubInspector{}, nil, nil).Handler()
	if rec := do(t, h, http.MethodGet, "/api/v1/watch"); rec.Code != http.StatusNotImplemented {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestSetupMountAllowsPostOnlyThere(t *testing.T) {
	called := false
	setup := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	h := NewServer(&stubInspector{}, nil, nil, WithSetup(setup)).Handler()
	if rec := do(t, h, http.MethodPost, "/api/v1/setup/aws/login"); rec.Code != http.StatusOK || !called {
		t.Errorf("POST setup = %d called=%v", rec.Code, called)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/pods"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST pods = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/setup/aws/login"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE setup = %d", rec.Code)
	}
	// Without the setup API mounted, its paths are read-only too.
	h = NewServer(&stubInspector{}, nil, nil).Handler()
	if rec := do(t, h, http.MethodPost, "/api/v1/setup/aws/login"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST setup without setup = %d", rec.Code)
	}
}
