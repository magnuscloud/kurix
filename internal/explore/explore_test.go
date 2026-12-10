package explore

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

type fakeBackend struct {
	types    []ResourceType
	rows     int
	discover atomic.Int32
	pages    atomic.Int32
	obj      map[string]any
}

func (f *fakeBackend) Discover(context.Context) ([]ResourceType, error) {
	f.discover.Add(1)
	return append([]ResourceType(nil), f.types...), nil
}

func (f *fakeBackend) List(_ context.Context, rt ResourceType, o ListOptions) (*Table, error) {
	f.pages.Add(1)
	start := 0
	fmt.Sscanf(o.Continue, "c%d", &start)
	end := min(start+int(o.Limit), f.rows)
	t := &Table{Columns: []Column{{Name: "Name"}}}
	for i := start; i < end; i++ {
		n := fmt.Sprintf("item-%04d", i)
		t.Rows = append(t.Rows, Row{Name: n, Cells: []any{n}})
	}
	if end < f.rows {
		t.Continue = fmt.Sprintf("c%d", end)
	}
	return t, nil
}

func (f *fakeBackend) Get(context.Context, ResourceType, string, string) (map[string]any, error) {
	return f.obj, nil
}

func (f *fakeBackend) ObjectEvents(context.Context, string, string, string) ([]Event, error) {
	return nil, nil
}

var (
	podType    = ResourceType{ID: "pods", Version: "v1", Kind: "Pod", Resource: "pods", Singular: "pod", ShortNames: []string{"po"}, Namespaced: true}
	secretType = ResourceType{ID: "secrets", Version: "v1", Kind: "Secret", Resource: "secrets", Namespaced: true}
	crdPods    = ResourceType{ID: "pods.example.com", Group: "example.com", Version: "v1", Kind: "Pod", Resource: "pods", Namespaced: true, Custom: true}
)

func TestResolvePrefersBuiltinAndAcceptsAliases(t *testing.T) {
	e := New(&fakeBackend{types: []ResourceType{crdPods, podType}})
	for _, name := range []string{"pods", "po", "Pod", "pod"} {
		rt, err := e.Resolve(context.Background(), name)
		if err != nil || rt.ID != "pods" {
			t.Errorf("Resolve(%q) = %v, %v; want core pods", name, rt.ID, err)
		}
	}
	if rt, _ := e.Resolve(context.Background(), "pods.example.com"); rt.ID != "pods.example.com" {
		t.Errorf("an exact ID must win, got %s", rt.ID)
	}
	if _, err := e.Resolve(context.Background(), "nope"); err == nil {
		t.Error("unknown type should fail")
	}
}

func TestTypesAreCached(t *testing.T) {
	fb := &fakeBackend{types: []ResourceType{podType}}
	e := New(fb)
	for i := 0; i < 5; i++ {
		if _, err := e.Types(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := fb.discover.Load(); n != 1 {
		t.Errorf("discovery ran %d times, want 1", n)
	}
}

func TestSearchPagesUntilEnoughMatches(t *testing.T) {
	fb := &fakeBackend{types: []ResourceType{podType}, rows: 1200}
	e := New(fb)
	tab, err := e.List(context.Background(), "pods", ListOptions{Query: "item-1100", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(tab.Rows) != 1 || tab.Rows[0].Name != "item-1100" {
		t.Fatalf("rows = %v", tab.Rows)
	}
	if tab.Scanned != 1200 || tab.Continue != "" {
		t.Errorf("scanned %d, continue %q: the whole list should have been read", tab.Scanned, tab.Continue)
	}
	// Without a query, exactly one page is read.
	fb.pages.Store(0)
	tab, _ = e.List(context.Background(), "pods", ListOptions{})
	if len(tab.Rows) != 500 || tab.Continue == "" || fb.pages.Load() != 1 {
		t.Errorf("plain list: %d rows, continue %q, %d pages", len(tab.Rows), tab.Continue, fb.pages.Load())
	}
}

func TestSearchStopsAtScanCap(t *testing.T) {
	fb := &fakeBackend{types: []ResourceType{podType}, rows: 20000}
	tab, err := New(fb).List(context.Background(), "pods", ListOptions{Query: "no-such-row"})
	if err != nil {
		t.Fatal(err)
	}
	if tab.Scanned > MaxScan+500 || tab.Continue == "" {
		t.Errorf("scanned %d, continue %q: a search must stop at the cap and offer more", tab.Scanned, tab.Continue)
	}
}

func TestMaskSecret(t *testing.T) {
	obj := map[string]any{
		"metadata":   map[string]any{"name": "s", "annotations": map[string]any{lastApplied: `{"data":{"password":"aHVudGVyMg=="}}`}},
		"data":       map[string]any{"password": "aHVudGVyMg=="},
		"stringData": map[string]any{"token": "abc123"},
	}
	Mask(secretType, obj)
	out := fmt.Sprint(obj)
	for _, leak := range []string{"aHVudGVyMg", "abc123"} {
		if strings.Contains(out, leak) {
			t.Errorf("secret value leaked (%s): %s", leak, out)
		}
	}
	if !strings.Contains(out, "<masked: 7 bytes>") { // "hunter2"
		t.Errorf("size of the decoded value not reported: %s", out)
	}
	// Other kinds are untouched.
	cm := map[string]any{"data": map[string]any{"k": "v"}}
	Mask(ResourceType{Kind: "ConfigMap"}, cm)
	if cm["data"].(map[string]any)["k"] != "v" {
		t.Error("a ConfigMap must not be masked")
	}
	// A CRD kind named Secret in another group is not a core Secret.
	other := map[string]any{"data": map[string]any{"k": "v"}}
	Mask(ResourceType{Group: "example.com", Kind: "Secret"}, other)
	if other["data"].(map[string]any)["k"] != "v" {
		t.Error("only the core Secret is masked")
	}
}

func TestYAMLHidesManagedFields(t *testing.T) {
	fb := &fakeBackend{types: []ResourceType{podType}, obj: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "p", "namespace": "n", "managedFields": []any{map[string]any{"manager": "kubectl"}}},
	}}
	e := New(fb)
	b, err := e.YAML(context.Background(), "pods", "n", "p", false)
	if err != nil || strings.Contains(string(b), "managedFields") {
		t.Errorf("err %v, yaml:\n%s", err, b)
	}
	fb.obj["metadata"].(map[string]any)["managedFields"] = []any{map[string]any{"manager": "kubectl"}}
	b, _ = e.YAML(context.Background(), "pods", "n", "p", true)
	if !strings.Contains(string(b), "managedFields") {
		t.Errorf("managed=true should keep managedFields:\n%s", b)
	}
}
