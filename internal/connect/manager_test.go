package connect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/live"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// fakeAPIServer answers /version like a Kubernetes API server.
func fakeAPIServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeKubeconfig(t *testing.T, path string, contexts map[string]string, current string) {
	t.Helper()
	s := "apiVersion: v1\nkind: Config\ncurrent-context: " + current + "\nclusters:\n"
	for name, server := range contexts {
		s += "- name: " + name + "\n  cluster:\n    server: " + server + "\n"
	}
	s += "contexts:\n"
	for name := range contexts {
		s += "- name: " + name + "\n  context:\n    cluster: " + name + "\n    user: u\n"
	}
	s += "users:\n- name: u\n  user:\n    token: t\n"
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUseSwitchesContextsAndMergesKurixKubeconfig(t *testing.T) {
	a, b := fakeAPIServer(t), fakeAPIServer(t)
	dir := t.TempDir()
	user := filepath.Join(dir, "user-config")
	writeKubeconfig(t, user, map[string]string{"minikube": a.URL}, "minikube")
	t.Setenv("KUBECONFIG", user)

	paths := onboard.PathsIn(filepath.Join(dir, "kurix"))
	if err := os.MkdirAll(paths.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	writeKubeconfig(t, paths.Kubeconfig, map[string]string{"prod/eu-west-1/web": b.URL}, "prod/eu-west-1/web")
	if err := onboard.SaveState(paths, &onboard.State{Clusters: []onboard.Cluster{{
		ID: "1/eu-west-1/web", Name: "web", AccountName: "prod", Region: "eu-west-1",
		Context: "prod/eu-west-1/web", Configured: true, Access: onboard.AccessDirect,
	}}}); err != nil {
		t.Fatal(err)
	}

	m := New(kube.Options{}, paths, nil)
	defer m.Close()
	if _, err := m.Health(context.Background()); !inspect.IsNotConnected(err) {
		t.Fatalf("before Use: err = %v", err)
	}
	if m.ConnectionError() == nil {
		t.Fatal("ConnectionError = nil before connecting")
	}

	// "" uses the current context of the first file that sets one.
	if err := m.Use(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if m.ContextName() != "minikube" || m.ConnectionError() != nil {
		t.Fatalf("context = %q err = %v", m.ContextName(), m.ConnectionError())
	}

	list, err := m.Contexts()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("contexts = %+v", list)
	}
	for _, c := range list {
		switch c.Name {
		case "minikube":
			if c.Source != "kubeconfig" || !c.Active {
				t.Errorf("minikube = %+v", c)
			}
		case "prod/eu-west-1/web":
			if c.Source != "aws" || c.Access != "direct" || c.Account != "prod" || c.Active {
				t.Errorf("web = %+v", c)
			}
		}
	}

	if err := m.Use(context.Background(), "prod/eu-west-1/web"); err != nil {
		t.Fatal(err)
	}
	if m.ContextName() != "prod/eu-west-1/web" {
		t.Fatalf("context = %q", m.ContextName())
	}

	// A failed switch keeps the working connection.
	if err := m.Use(context.Background(), "missing"); err == nil {
		t.Fatal("Use(missing) = nil")
	}
	if m.ContextName() != "prod/eu-west-1/web" || m.ConnectionError() != nil {
		t.Fatalf("after failed switch: %q %v", m.ContextName(), m.ConnectionError())
	}
}

func TestUseRefreshesLiveSubscribers(t *testing.T) {
	a := fakeAPIServer(t)
	dir := t.TempDir()
	user := filepath.Join(dir, "config")
	writeKubeconfig(t, user, map[string]string{"one": a.URL}, "one")
	t.Setenv("KUBECONFIG", user)

	hub := live.New(nil)
	changes, cancel := hub.Subscribe()
	defer cancel()
	m := New(kube.Options{}, onboard.PathsIn(filepath.Join(dir, "kurix")), nil).WithLive(hub)
	defer m.Close()
	if err := m.Use(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-changes:
		if len(c.Kinds) != len(live.AllKinds) {
			t.Errorf("kinds = %v, want every kind after a switch", c.Kinds)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change notified after connecting")
	}
}
