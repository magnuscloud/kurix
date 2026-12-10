package demo

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	clienttesting "k8s.io/client-go/testing"

	"github.com/magnuscloud/kurix/internal/explore"
	"github.com/magnuscloud/kurix/internal/inspect"
)

// demoKind is one resource type the demo explorer serves, read from the fake
// clientset's object tracker.
type demoKind struct {
	rt  explore.ResourceType
	gvk schema.GroupVersionKind
}

func dk(group, version, kind, resource, singular string, ns bool, short ...string) demoKind {
	id := resource
	if group != "" {
		id += "." + group
	}
	return demoKind{
		rt: explore.ResourceType{ID: id, Group: group, Version: version, Kind: kind, Resource: resource,
			Singular: singular, ShortNames: short, Namespaced: ns, Custom: group != "" && strings.Contains(group, ".") && !strings.HasSuffix(group, ".k8s.io")},
		gvk: schema.GroupVersionKind{Group: group, Version: version, Kind: kind},
	}
}

var demoKinds = []demoKind{
	dk("", "v1", "Pod", "pods", "pod", true, "po"),
	dk("", "v1", "Service", "services", "service", true, "svc"),
	dk("", "v1", "ConfigMap", "configmaps", "configmap", true, "cm"),
	dk("", "v1", "Secret", "secrets", "secret", true),
	dk("", "v1", "Event", "events", "event", true, "ev"),
	dk("", "v1", "Node", "nodes", "node", false, "no"),
	dk("", "v1", "Namespace", "namespaces", "namespace", false, "ns"),
	dk("", "v1", "PersistentVolume", "persistentvolumes", "persistentvolume", false, "pv"),
	dk("", "v1", "PersistentVolumeClaim", "persistentvolumeclaims", "persistentvolumeclaim", true, "pvc"),
	dk("", "v1", "ResourceQuota", "resourcequotas", "resourcequota", true, "quota"),
	dk("", "v1", "LimitRange", "limitranges", "limitrange", true, "limits"),
	dk("", "v1", "ServiceAccount", "serviceaccounts", "serviceaccount", true, "sa"),
	dk("apps", "v1", "Deployment", "deployments", "deployment", true, "deploy"),
	dk("apps", "v1", "ReplicaSet", "replicasets", "replicaset", true, "rs"),
	dk("apps", "v1", "StatefulSet", "statefulsets", "statefulset", true, "sts"),
	dk("apps", "v1", "DaemonSet", "daemonsets", "daemonset", true, "ds"),
	dk("batch", "v1", "Job", "jobs", "job", true),
	dk("batch", "v1", "CronJob", "cronjobs", "cronjob", true, "cj"),
	dk("networking.k8s.io", "v1", "Ingress", "ingresses", "ingress", true, "ing"),
	dk("networking.k8s.io", "v1", "NetworkPolicy", "networkpolicies", "networkpolicy", true, "netpol"),
}

// A custom resource definition the demo cluster "has installed", so the
// explorer shows how custom resources appear next to the built-in types.
var certType = explore.ResourceType{
	ID: "certificates.cert-manager.io", Group: "cert-manager.io", Version: "v1", Kind: "Certificate",
	Resource: "certificates", Singular: "certificate", ShortNames: []string{"cert", "certs"}, Namespaced: true, Custom: true,
}

var issuerType = explore.ResourceType{
	ID: "clusterissuers.cert-manager.io", Group: "cert-manager.io", Version: "v1", Kind: "ClusterIssuer",
	Resource: "clusterissuers", Singular: "clusterissuer", Namespaced: false, Custom: true,
}

// ExploreBackend is the demo cluster's explorer backend. It reads the fake
// clientset, so what it shows follows the simulated cluster.
type ExploreBackend struct {
	tracker clienttesting.ObjectTracker
	now     func() time.Time
}

// Backend returns the explorer backend for the demo clientset cs.
func Backend(cs kubernetes.Interface) explore.Backend {
	t, _ := cs.(interface {
		Tracker() clienttesting.ObjectTracker
	})
	b := &ExploreBackend{now: time.Now}
	if t != nil {
		b.tracker = t.Tracker()
	}
	return b
}

func (b *ExploreBackend) Discover(context.Context) ([]explore.ResourceType, error) {
	out := make([]explore.ResourceType, 0, len(demoKinds)+2)
	for _, k := range demoKinds {
		out = append(out, k.rt)
	}
	return append(out, certType, issuerType), nil
}

func (b *ExploreBackend) kind(rt explore.ResourceType) (demoKind, bool) {
	for _, k := range demoKinds {
		if k.rt.ID == rt.ID {
			return k, true
		}
	}
	return demoKind{}, false
}

// objects returns every object of a type as unstructured content.
func (b *ExploreBackend) objects(rt explore.ResourceType, ns string) ([]map[string]any, error) {
	switch rt.ID {
	case certType.ID:
		return b.certificates(ns), nil
	case issuerType.ID:
		return []map[string]any{b.issuer()}, nil
	}
	k, ok := b.kind(rt)
	if !ok || b.tracker == nil {
		return nil, &explore.APIError{Code: 404, Message: "the server could not find the requested resource"}
	}
	gvr := schema.GroupVersionResource{Group: k.gvk.Group, Version: k.gvk.Version, Resource: rt.Resource}
	list, err := b.tracker.List(gvr, k.gvk, ns)
	if err != nil {
		return nil, err
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(it)
		if err != nil {
			return nil, err
		}
		m["apiVersion"] = apiVersion(k.gvk)
		m["kind"] = k.gvk.Kind
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		a, c := (&unstructured.Unstructured{Object: out[i]}), (&unstructured.Unstructured{Object: out[j]})
		if a.GetNamespace() != c.GetNamespace() {
			return a.GetNamespace() < c.GetNamespace()
		}
		return a.GetName() < c.GetName()
	})
	return out, nil
}

func apiVersion(g schema.GroupVersionKind) string {
	if g.Group == "" {
		return g.Version
	}
	return g.Group + "/" + g.Version
}

func (b *ExploreBackend) certificates(ns string) []map[string]any {
	mk := func(ns, name, secret string, ready bool, reason string, created time.Duration) map[string]any {
		status := "True"
		if !ready {
			status = "False"
		}
		return map[string]any{
			"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
			"metadata": map[string]any{
				"name": name, "namespace": ns, "uid": "demo-" + name,
				"creationTimestamp": b.now().Add(-created).UTC().Format(time.RFC3339),
				"labels":            map[string]any{"app": "frontend"},
			},
			"spec": map[string]any{
				"secretName": secret, "dnsNames": []any{name + ".example.com"},
				"issuerRef": map[string]any{"name": "letsencrypt-prod", "kind": "ClusterIssuer"},
			},
			"status": map[string]any{
				"notAfter": b.now().Add(60 * 24 * time.Hour).UTC().Format(time.RFC3339),
				"conditions": []any{map[string]any{"type": "Ready", "status": status, "reason": reason,
					"message":            map[bool]string{true: "Certificate is up to date and has not expired", false: "Issuing certificate as Secret does not exist"}[ready],
					"lastTransitionTime": b.now().Add(-created).UTC().Format(time.RFC3339)}},
			},
		}
	}
	all := []map[string]any{
		mk("application-dev", "frontend-tls", "frontend-tls", true, "Ready", 30*24*time.Hour),
		mk("platform", "ingress-wildcard", "ingress-wildcard-tls", false, "DoesNotExist", 2*time.Hour),
	}
	if ns == "" {
		return all
	}
	var out []map[string]any
	for _, c := range all {
		if (&unstructured.Unstructured{Object: c}).GetNamespace() == ns {
			out = append(out, c)
		}
	}
	return out
}

func (b *ExploreBackend) issuer() map[string]any {
	return map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "ClusterIssuer",
		"metadata": map[string]any{"name": "letsencrypt-prod", "uid": "demo-issuer",
			"creationTimestamp": b.now().Add(-90 * 24 * time.Hour).UTC().Format(time.RFC3339)},
		"spec":   map[string]any{"acme": map[string]any{"server": "https://acme-v02.api.letsencrypt.org/directory", "email": "ops@example.com"}},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "ACMEAccountRegistered", "message": "The ACME account was registered with the ACME server"}}},
	}
}

func get(m map[string]any, path ...string) string {
	v, _, _ := unstructured.NestedString(m, path...)
	return v
}

// columns and cells give each demo type the columns kubectl get would show.
func (b *ExploreBackend) columns(rt explore.ResourceType) []explore.Column {
	c := func(names ...string) []explore.Column {
		var out []explore.Column
		for _, n := range names {
			out = append(out, explore.Column{Name: n, Type: "string"})
		}
		return out
	}
	wide := func(cols []explore.Column, names ...string) []explore.Column {
		for _, n := range names {
			cols = append(cols, explore.Column{Name: n, Type: "string", Priority: 1})
		}
		return cols
	}
	switch rt.ID {
	case "pods":
		return wide(c("Name", "Ready", "Status", "Restarts", "Age"), "IP", "Node")
	case "deployments.apps":
		return wide(c("Name", "Ready", "Up-to-date", "Available", "Age"), "Containers", "Images")
	case "nodes":
		return wide(c("Name", "Status", "Roles", "Age", "Version"), "Internal-IP")
	case "namespaces":
		return c("Name", "Status", "Age")
	case "services":
		return wide(c("Name", "Type", "Cluster-IP", "Port(s)", "Age"), "Selector")
	case "events":
		return c("Last Seen", "Type", "Reason", "Object", "Message")
	case "secrets":
		return c("Name", "Type", "Data", "Age")
	case "configmaps":
		return c("Name", "Data", "Age")
	case certType.ID:
		return wide(c("Name", "Ready", "Secret", "Age"), "Issuer")
	}
	return c("Name", "Age")
}

func (b *ExploreBackend) cells(rt explore.ResourceType, m map[string]any) []any {
	u := &unstructured.Unstructured{Object: m}
	age := explore.HumanAge(u.GetCreationTimestamp().Time, b.now())
	name := u.GetName()
	switch rt.ID {
	case "pods":
		var p corev1.Pod
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(m, &p)
		pi := inspect.PodInfoOf(&p)
		status := pi.Reason
		if status == "" {
			status = pi.Phase
		}
		return []any{name, pi.Ready, status, fmt.Sprint(pi.Restarts), age, p.Status.PodIP, p.Spec.NodeName}
	case "deployments.apps":
		var d appsv1.Deployment
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(m, &d)
		want := int32(1)
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
		var cn, im []string
		for _, c := range d.Spec.Template.Spec.Containers {
			cn, im = append(cn, c.Name), append(im, c.Image)
		}
		return []any{name, fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, want), fmt.Sprint(d.Status.UpdatedReplicas), fmt.Sprint(d.Status.AvailableReplicas), age, strings.Join(cn, ","), strings.Join(im, ",")}
	case "nodes":
		var n corev1.Node
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(m, &n)
		ni := inspect.NodeInfoOf(&n)
		status := "Ready"
		if ni.Status != inspect.StatusHealthy {
			status = "NotReady"
		}
		var roles []string
		for k := range n.Labels {
			if r, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok {
				roles = append(roles, r)
			}
		}
		sort.Strings(roles)
		ip := ""
		for _, a := range n.Status.Addresses {
			if a.Type == corev1.NodeInternalIP {
				ip = a.Address
			}
		}
		return []any{name, status, strings.Join(roles, ","), age, n.Status.NodeInfo.KubeletVersion, ip}
	case "namespaces":
		return []any{name, get(m, "status", "phase"), age}
	case "services":
		var s corev1.Service
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(m, &s)
		var ports []string
		for _, p := range s.Spec.Ports {
			ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
		}
		return []any{name, string(s.Spec.Type), s.Spec.ClusterIP, strings.Join(ports, ","), age, labels.SelectorFromSet(s.Spec.Selector).String()}
	case "events":
		var e corev1.Event
		_ = runtime.DefaultUnstructuredConverter.FromUnstructured(m, &e)
		return []any{explore.HumanAge(e.LastTimestamp.Time, b.now()), e.Type, e.Reason, strings.ToLower(e.InvolvedObject.Kind) + "/" + e.InvolvedObject.Name, e.Message}
	case "secrets":
		d, _, _ := unstructured.NestedMap(m, "data")
		return []any{name, get(m, "type"), fmt.Sprint(len(d)), age}
	case "configmaps":
		d, _, _ := unstructured.NestedMap(m, "data")
		return []any{name, fmt.Sprint(len(d)), age}
	case certType.ID:
		ready := ""
		if cs, ok, _ := unstructured.NestedSlice(m, "status", "conditions"); ok && len(cs) > 0 {
			ready, _ = cs[0].(map[string]any)["status"].(string)
		}
		return []any{name, ready, get(m, "spec", "secretName"), age, get(m, "spec", "issuerRef", "name")}
	}
	return []any{name, age}
}

func (b *ExploreBackend) List(_ context.Context, rt explore.ResourceType, o explore.ListOptions) (*explore.Table, error) {
	items, err := b.objects(rt, o.Namespace)
	if err != nil {
		return nil, err
	}
	var sel labels.Selector = labels.Everything()
	if o.LabelSelector != "" {
		if sel, err = labels.Parse(o.LabelSelector); err != nil {
			return nil, &explore.APIError{Code: 400, Message: err.Error()}
		}
	}
	// A continue token is the index to resume at, like a real one is a key.
	start := 0
	if o.Continue != "" {
		if _, err := fmt.Sscanf(o.Continue, "demo-%d", &start); err != nil {
			return nil, &explore.APIError{Code: 410, Message: "the continue token has expired"}
		}
	}
	t := &explore.Table{Type: rt, Columns: b.columns(rt), Rows: []explore.Row{}}
	var matched []map[string]any
	for _, m := range items {
		if sel.Matches(labels.Set((&unstructured.Unstructured{Object: m}).GetLabels())) {
			matched = append(matched, m)
		}
	}
	if o.Limit <= 0 {
		o.Limit = explore.DefaultLimit
	}
	end := start + int(o.Limit)
	if end > len(matched) {
		end = len(matched)
	}
	for _, m := range matched[min(start, len(matched)):end] {
		u := &unstructured.Unstructured{Object: m}
		t.Rows = append(t.Rows, explore.Row{Name: u.GetName(), Namespace: u.GetNamespace(), Cells: b.cells(rt, m)})
	}
	if end < len(matched) {
		t.Continue = fmt.Sprintf("demo-%d", end)
		rem := int64(len(matched) - end)
		t.Remaining = &rem
	}
	return t, nil
}

func (b *ExploreBackend) Get(ctx context.Context, rt explore.ResourceType, ns, name string) (map[string]any, error) {
	items, err := b.objects(rt, ns)
	if err != nil {
		return nil, err
	}
	for _, m := range items {
		u := &unstructured.Unstructured{Object: m}
		if u.GetName() == name && (ns == "" || u.GetNamespace() == ns) {
			return m, nil
		}
	}
	return nil, &explore.APIError{Code: 404, Message: apierrors.NewNotFound(schema.GroupResource{Group: rt.Group, Resource: rt.Resource}, name).Error()}
}

func (b *ExploreBackend) ObjectEvents(ctx context.Context, ns, kind, name string) ([]explore.Event, error) {
	rt := explore.ResourceType{ID: "events", Version: "v1", Kind: "Event", Resource: "events", Namespaced: true}
	items, err := b.objects(rt, ns)
	if err != nil {
		return nil, err
	}
	var out []explore.Event
	for _, m := range items {
		var e corev1.Event
		if runtime.DefaultUnstructuredConverter.FromUnstructured(m, &e) != nil {
			continue
		}
		if e.InvolvedObject.Name != name || !strings.EqualFold(e.InvolvedObject.Kind, kind) {
			continue
		}
		out = append(out, explore.Event{Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count,
			Source: e.Source.Component, LastSeen: e.LastTimestamp.Time})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out, nil
}
