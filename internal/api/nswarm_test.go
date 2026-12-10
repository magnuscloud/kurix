package api

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/magnuscloud/kurix/internal/inspect"
)

type nsStub struct{ Inspector }

func (nsStub) CacheContext() string { return "c1" }
func (nsStub) Namespaces(context.Context) ([]inspect.NamespaceInfo, error) {
	return []inspect.NamespaceInfo{{Name: "shop"}}, nil
}
func (nsStub) Namespace(_ context.Context, n string) (*inspect.NamespaceDetail, error) {
	return &inspect.NamespaceDetail{NamespaceInfo: inspect.NamespaceInfo{Name: n}}, nil
}
func (nsStub) NamespaceSection(context.Context, string, string) (any, error) {
	return map[string]string{"ok": "1"}, nil
}

func TestSnapshotNamespaces(t *testing.T) {
	snaps := NewSnapshots(t.TempDir())
	s := NewServer(nsStub{}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), WithSnapshots(snaps))
	if !s.snapshotNamespaces(context.Background(), "c1", nsStub{}) {
		t.Fatal("snapshot run failed")
	}
	for _, k := range []string{"/api/v1/namespaces/shop?", "/api/v1/namespaces/shop/config?", "/api/v1/namespaces/shop/usage?"} {
		if _, _, ok := snaps.Load("c1", k); !ok {
			t.Errorf("no snapshot for %s", k)
		}
	}
}
