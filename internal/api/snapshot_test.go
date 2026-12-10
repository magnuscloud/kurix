package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
)

type slowInsp struct {
	mu    sync.Mutex
	delay time.Duration
	err   error
}

func (s *slowInsp) set(d time.Duration, err error) {
	s.mu.Lock()
	s.delay, s.err = d, err
	s.mu.Unlock()
}
func (s *slowInsp) get() (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delay, s.err
}

func (s *slowInsp) CacheContext() string { return "ctx/a" }
func (s *slowInsp) Health(ctx context.Context) (*inspect.ClusterHealth, error) {
	d, err := s.get()
	time.Sleep(d)
	if err != nil {
		return nil, err
	}
	return &inspect.ClusterHealth{Context: "ctx/a"}, nil
}
func (s *slowInsp) Nodes(context.Context) ([]inspect.NodeInfo, error) { return nil, nil }
func (s *slowInsp) Pods(context.Context, string) ([]inspect.PodInfo, error) {
	return nil, nil
}
func (s *slowInsp) Deployments(context.Context, string) ([]inspect.DeploymentInfo, error) {
	return nil, nil
}
func (s *slowInsp) Events(context.Context, inspect.EventFilter) ([]inspect.EventInfo, error) {
	return nil, nil
}

func get(h http.Handler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/health", nil))
	return rec
}

func TestSnapshotServedWhileLiveIsSlow(t *testing.T) {
	dir := t.TempDir()
	insp := &slowInsp{}
	h := NewServer(insp, nil, nil, WithSnapshots(NewSnapshots(dir))).Handler()

	first := get(h)
	if first.Code != 200 || first.Header().Get(CachedHeader) != "" {
		t.Fatalf("first request must be live: %d %v", first.Code, first.Header())
	}
	time.Sleep(50 * time.Millisecond) // the save happens right after the live answer

	insp.set(2*time.Second, nil)
	start := time.Now()
	slow := get(h)
	if slow.Header().Get(CachedHeader) == "" || time.Since(start) > time.Second {
		t.Fatalf("a slow live answer must give way to the saved one (%v, %v)", time.Since(start), slow.Header())
	}

	insp.set(0, context.DeadlineExceeded)
	if r := get(h); r.Header().Get(CachedHeader) == "" {
		t.Fatal("an error with saved data available must serve the saved data")
	}

	// Files are private.
	var found bool
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			found = true
			if fi, _ := d.Info(); fi.Mode().Perm() != 0o600 {
				t.Errorf("%s is %v, want 0600", p, fi.Mode().Perm())
			}
		}
		return nil
	})
	if !found {
		t.Fatal("nothing was saved")
	}
}
