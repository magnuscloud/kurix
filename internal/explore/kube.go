package explore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

// KubeBackend reads a real cluster: discovery for the type catalog, the
// server's own Table printer for lists (so every type, custom resources
// included, gets the columns kubectl get shows), and the dynamic client for
// single objects. Only GET requests are made.
type KubeBackend struct {
	disc discovery.DiscoveryInterface
	dyn  dynamic.Interface
	http *http.Client
	base *url.URL
}

// NewKubeBackend returns a backend for the cluster cfg points at. The
// config's TLS and transport settings (HTTP/1.1 for tunnels, credentials)
// apply to every request.
func NewKubeBackend(cfg *rest.Config) (*KubeBackend, error) {
	disc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	base, _, err := rest.DefaultServerUrlFor(cfg)
	if err != nil {
		return nil, err
	}
	return &KubeBackend{disc: disc, dyn: dyn, http: hc, base: base}, nil
}

// builtinGroup reports whether a group is part of Kubernetes itself.
func builtinGroup(g string) bool {
	return g == "" || !strings.Contains(g, ".") || strings.HasSuffix(g, ".k8s.io")
}

func hasVerbs(v metav1.Verbs, want ...string) bool {
	for _, w := range want {
		found := false
		for _, x := range v {
			if x == w {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func typeID(resource, group string) string {
	if group == "" {
		return resource
	}
	return resource + "." + group
}

// Discover lists the resource types served, using each group's preferred
// version. A group that fails discovery (an unavailable aggregated API such
// as metrics) is skipped; the rest still load.
func (b *KubeBackend) Discover(ctx context.Context) ([]ResourceType, error) {
	type result struct {
		lists []*metav1.APIResourceList
		err   error
	}
	ch := make(chan result, 1)
	go func() { // the discovery client takes no context
		l, err := b.disc.ServerPreferredResources()
		ch <- result{l, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if res.err != nil && !discovery.IsGroupDiscoveryFailedError(res.err) && len(res.lists) == 0 {
		return nil, fmt.Errorf("discovering API resources: %w", res.err)
	}
	var out []ResourceType
	for _, l := range res.lists {
		if l == nil {
			continue
		}
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !hasVerbs(r.Verbs, "get", "list") {
				continue
			}
			g := r.Group
			if g == "" {
				g = gv.Group
			}
			v := r.Version
			if v == "" {
				v = gv.Version
			}
			out = append(out, ResourceType{
				ID: typeID(r.Name, g), Group: g, Version: v, Kind: r.Kind, Resource: r.Name,
				Singular: r.SingularName, ShortNames: r.ShortNames, Namespaced: r.Namespaced,
				Custom: !builtinGroup(g),
			})
		}
	}
	if len(out) == 0 && res.err != nil {
		return nil, fmt.Errorf("discovering API resources: %w", res.err)
	}
	return out, nil
}

func gvr(rt ResourceType) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: rt.Group, Version: rt.Version, Resource: rt.Resource}
}

func (b *KubeBackend) listURL(rt ResourceType, ns string) string {
	p := "/api/" + rt.Version
	if rt.Group != "" {
		p = "/apis/" + rt.Group + "/" + rt.Version
	}
	if rt.Namespaced && ns != "" {
		p += "/namespaces/" + url.PathEscape(ns)
	}
	return strings.TrimSuffix(b.base.String(), "/") + p + "/" + rt.Resource
}

type tableResponse struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Continue           string `json:"continue"`
		RemainingItemCount *int64 `json:"remainingItemCount"`
	} `json:"metadata"`
	ColumnDefinitions []struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Priority int    `json:"priority"`
	} `json:"columnDefinitions"`
	Rows []struct {
		Cells  []any `json:"cells"`
		Object struct {
			Metadata struct {
				Name              string    `json:"name"`
				Namespace         string    `json:"namespace"`
				CreationTimestamp time.Time `json:"creationTimestamp"`
			} `json:"metadata"`
		} `json:"object"`
	} `json:"rows"`
	// A server that cannot print a Table answers with a plain list.
	Items []struct {
		Metadata struct {
			Name              string    `json:"name"`
			Namespace         string    `json:"namespace"`
			CreationTimestamp time.Time `json:"creationTimestamp"`
		} `json:"metadata"`
	} `json:"items"`
}

const tableAccept = "application/json;as=Table;v=v1;g=meta.k8s.io,application/json"

// List reads one page as a Table.
func (b *KubeBackend) List(ctx context.Context, rt ResourceType, o ListOptions) (*Table, error) {
	q := url.Values{}
	q.Set("limit", fmt.Sprint(o.Limit))
	if o.Continue != "" {
		q.Set("continue", o.Continue)
	}
	if o.LabelSelector != "" {
		q.Set("labelSelector", o.LabelSelector)
	}
	if o.FieldSelector != "" {
		q.Set("fieldSelector", o.FieldSelector)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.listURL(rt, o.Namespace)+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", tableAccept)
	req.Header.Set("User-Agent", "kurix")
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, apiError(resp.StatusCode, body)
	}
	var tr tableResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("decoding %s list: %w", rt.ID, err)
	}
	t := &Table{Type: rt, Rows: []Row{}, Continue: tr.Metadata.Continue, Remaining: tr.Metadata.RemainingItemCount}
	if tr.Kind == "Table" {
		for _, c := range tr.ColumnDefinitions {
			t.Columns = append(t.Columns, Column{Name: c.Name, Type: c.Type, Priority: c.Priority})
		}
		for _, r := range tr.Rows {
			row := Row{Name: r.Object.Metadata.Name, Namespace: r.Object.Metadata.Namespace, Cells: r.Cells}
			if row.Name == "" && len(r.Cells) > 0 {
				row.Name, _ = r.Cells[0].(string)
			}
			t.Rows = append(t.Rows, row)
		}
		return t, nil
	}
	t.Columns = []Column{{Name: "Name", Type: "string"}, {Name: "Age", Type: "string"}}
	for _, it := range tr.Items {
		m := it.Metadata
		t.Rows = append(t.Rows, Row{Name: m.Name, Namespace: m.Namespace, Cells: []any{m.Name, HumanAge(m.CreationTimestamp, time.Now())}})
	}
	return t, nil
}

func apiError(code int, body []byte) error {
	var st metav1.Status
	msg := ""
	if json.Unmarshal(body, &st) == nil {
		msg = st.Message
	}
	if msg == "" {
		msg = fmt.Sprintf("the API server answered %d %s", code, http.StatusText(code))
	}
	return &APIError{Code: code, Message: msg}
}

func fromK8s(err error) error {
	if err == nil {
		return nil
	}
	type statusErr interface{ Status() metav1.Status }
	if se, ok := err.(statusErr); ok {
		s := se.Status()
		return &APIError{Code: int(s.Code), Message: s.Message}
	}
	return err
}

// Get reads one object.
func (b *KubeBackend) Get(ctx context.Context, rt ResourceType, namespace, name string) (map[string]any, error) {
	var (
		u   interface{ UnstructuredContent() map[string]any }
		err error
	)
	if rt.Namespaced {
		u, err = b.dyn.Resource(gvr(rt)).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	} else {
		u, err = b.dyn.Resource(gvr(rt)).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, fromK8s(err)
	}
	return u.UnstructuredContent(), nil
}

var eventsGVR = schema.GroupVersionResource{Version: "v1", Resource: "events"}

// ObjectEvents lists the events whose involved object is the one given.
func (b *KubeBackend) ObjectEvents(ctx context.Context, namespace, kind, name string) ([]Event, error) {
	sel := fmt.Sprintf("involvedObject.name=%s,involvedObject.kind=%s", name, kind)
	var ri dynamic.ResourceInterface = b.dyn.Resource(eventsGVR)
	if namespace != "" {
		ri = b.dyn.Resource(eventsGVR).Namespace(namespace)
	}
	l, err := ri.List(ctx, metav1.ListOptions{FieldSelector: sel, Limit: 200})
	if err != nil {
		return nil, fromK8s(err)
	}
	var out []Event
	for _, it := range l.Items {
		o := it.Object
		ev := Event{Type: str(o, "type"), Reason: str(o, "reason"), Message: str(o, "message"),
			Source: firstNonEmpty(str(o, "source", "component"), str(o, "reportingComponent"))}
		if n, ok := num(o, "count"); ok {
			ev.Count = int32(n)
		}
		for _, k := range []string{"lastTimestamp", "eventTime", "firstTimestamp"} {
			if t, err := time.Parse(time.RFC3339, str(o, k)); err == nil {
				ev.LastSeen = t
				break
			}
		}
		if ev.LastSeen.IsZero() {
			ev.LastSeen = it.GetCreationTimestamp().Time
		}
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	if len(out) > 50 {
		out = out[:50]
	}
	return out, nil
}

// HumanAge formats the time since t like kubectl's AGE column.
func HumanAge(t, now time.Time) string {
	if t.IsZero() {
		return "<unknown>"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "0s"
	case d < 2*time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < 3*time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
