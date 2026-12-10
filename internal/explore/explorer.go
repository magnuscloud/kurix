package explore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// typesTTL is how long the discovered resource types are reused. They change
// only when a CRD is installed, and discovery is the slowest call there is.
const typesTTL = 2 * time.Minute

// Explorer browses one cluster through a Backend. It is safe for concurrent
// use. Nothing is cached except the type catalog; every list and get reads
// the API server, one page at a time.
type Explorer struct {
	be  Backend
	now func() time.Time

	mu      sync.Mutex
	types   []ResourceType
	at      time.Time
	busy    chan struct{} // non-nil while a discovery runs
	lastErr error
}

// New returns an Explorer over be.
func New(be Backend) *Explorer { return &Explorer{be: be, now: time.Now} }

// Types returns every resource type the cluster serves that can be read,
// built-in types first. Discovery asks the API server for every API group,
// which takes a while over a tunnel, so it runs on its own (not tied to the
// request that wanted it, which a page change would cancel) and its result is
// kept: an old catalog is served at once while a new one is fetched behind it,
// and a discovery that fails after one succeeded keeps the old catalog.
func (e *Explorer) Types(ctx context.Context) ([]ResourceType, error) {
	e.mu.Lock()
	if e.types != nil {
		t := e.types
		if e.now().Sub(e.at) >= typesTTL && e.busy == nil {
			e.refresh()
		}
		e.mu.Unlock()
		return t, nil
	}
	if e.busy == nil {
		e.refresh()
	}
	wait := e.busy
	e.mu.Unlock()
	select {
	case <-wait:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.types != nil {
		return e.types, nil
	}
	return nil, e.lastErr
}

// refresh starts a discovery in the background. e.mu must be held.
func (e *Explorer) refresh() {
	done := make(chan struct{})
	e.busy = done
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		ts, err := e.be.Discover(bg)
		e.mu.Lock()
		defer e.mu.Unlock()
		defer func() {
			e.busy = nil
			close(done)
		}()
		if err != nil {
			e.lastErr = err
			e.at = e.now() // do not retry on every request
			if e.types == nil {
				e.at = time.Time{}
			}
			return
		}
		sort.SliceStable(ts, func(i, j int) bool {
			a, b := ts[i], ts[j]
			if a.Custom != b.Custom {
				return !a.Custom
			}
			if (a.Group == "") != (b.Group == "") {
				return a.Group == ""
			}
			if a.Group != b.Group {
				return a.Group < b.Group
			}
			return a.Resource < b.Resource
		})
		e.types, e.at, e.lastErr = ts, e.now(), nil
	}()
}

// Resolve finds a type by its ID, or by anything kubectl accepts: the plural,
// singular, kind or a short name ("po", "deploy"). The core group wins a tie.
func (e *Explorer) Resolve(ctx context.Context, name string) (ResourceType, error) {
	ts, err := e.Types(ctx)
	if err != nil {
		return ResourceType{}, err
	}
	return resolve(ts, name)
}

func resolve(ts []ResourceType, name string) (ResourceType, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return ResourceType{}, fmt.Errorf("%w: a resource type is required", ErrBadRequest)
	}
	for _, t := range ts {
		if t.ID == n {
			return t, nil
		}
	}
	for _, t := range ts { // ts is sorted: core and built-in types come first
		if t.Resource == n || strings.ToLower(t.Singular) == n || strings.ToLower(t.Kind) == n {
			return t, nil
		}
		for _, s := range t.ShortNames {
			if s == n {
				return t, nil
			}
		}
	}
	return ResourceType{}, fmt.Errorf("%w %q", ErrUnknownType, name)
}

// List returns a page of objects of one type.
func (e *Explorer) List(ctx context.Context, typ string, o ListOptions) (*Table, error) {
	rt, err := e.Resolve(ctx, typ)
	if err != nil {
		return nil, err
	}
	if !rt.Namespaced {
		o.Namespace = ""
	}
	if o.Limit <= 0 || o.Limit > DefaultLimit {
		o.Limit = DefaultLimit
	}
	q := strings.ToLower(strings.TrimSpace(o.Query))
	if q == "" {
		t, err := e.be.List(ctx, rt, o)
		if err != nil {
			return nil, err
		}
		t.Type = rt
		t.Scanned = len(t.Rows)
		return t, nil
	}

	// A search reads whole pages until enough rows match, so a name on the
	// third page is still found without ever asking for the whole list.
	want := int(o.Limit)
	var out *Table
	for {
		page := o
		page.Query = ""
		t, err := e.be.List(ctx, rt, page)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = &Table{Type: rt, Columns: t.Columns, Rows: []Row{}}
		}
		out.Scanned += len(t.Rows)
		for _, r := range t.Rows {
			if rowMatches(r, q) {
				out.Rows = append(out.Rows, r)
			}
		}
		out.Continue, out.Remaining = t.Continue, t.Remaining
		if t.Continue == "" || len(out.Rows) >= want || out.Scanned >= MaxScan || ctx.Err() != nil {
			break
		}
		o.Continue = t.Continue
	}
	return out, ctx.Err()
}

func rowMatches(r Row, q string) bool {
	if containsFold(r.Name, q) || containsFold(r.Namespace, q) {
		return true
	}
	for _, c := range r.Cells {
		if s, ok := c.(string); ok && containsFold(s, q) {
			return true
		}
	}
	return false
}

// Object returns one object with Secret values masked.
func (e *Explorer) Object(ctx context.Context, typ, namespace, name string) (ResourceType, map[string]any, error) {
	rt, err := e.Resolve(ctx, typ)
	if err != nil {
		return rt, nil, err
	}
	if name == "" {
		return rt, nil, badRequest("a name is required")
	}
	if rt.Namespaced && namespace == "" {
		return rt, nil, badRequest("%s is namespaced: a namespace is required", rt.ID)
	}
	if !rt.Namespaced {
		namespace = ""
	}
	obj, err := e.be.Get(ctx, rt, namespace, name)
	if err != nil {
		return rt, nil, err
	}
	Mask(rt, obj)
	return rt, obj, nil
}

// YAML returns one object as YAML, the way kubectl get -o yaml prints it:
// without managedFields unless managed is set. Secret values are masked.
func (e *Explorer) YAML(ctx context.Context, typ, namespace, name string, managed bool) ([]byte, error) {
	_, obj, err := e.Object(ctx, typ, namespace, name)
	if err != nil {
		return nil, err
	}
	if !managed {
		if md, ok := obj["metadata"].(map[string]any); ok {
			delete(md, "managedFields")
		}
	}
	return yaml.Marshal(obj)
}
