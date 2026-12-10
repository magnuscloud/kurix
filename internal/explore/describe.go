package explore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
)

// KV is one labelled value.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Section is a titled group of values (ports, capacity, data keys...).
type Section struct {
	Title string `json:"title"`
	Rows  []KV   `json:"rows"`
}

// Owner is an owner reference.
type Owner struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Controller bool   `json:"controller,omitempty"`
}

// Condition is one status condition.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Since   string `json:"since,omitempty"`
}

// Container is one container of a pod.
type Container struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Init     bool   `json:"init,omitempty"`
	Ready    bool   `json:"ready"`
	State    string `json:"state,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Restarts int64  `json:"restarts"`
	// LastTermination is why the previous run ended, when there was one;
	// logs of that run are available.
	LastTermination string `json:"lastTermination,omitempty"`
	Ports           string `json:"ports,omitempty"`
	Resources       string `json:"resources,omitempty"`
}

// Related is an object connected to the described one (the pods a workload
// owns, by selector).
type Related struct {
	TypeID    string `json:"typeId"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Status    string `json:"status,omitempty"`
}

// Description is a kubectl-describe-style view of one object.
type Description struct {
	Type        ResourceType      `json:"type"`
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace,omitempty"`
	APIVersion  string            `json:"apiVersion"`
	CreatedAt   string            `json:"createdAt,omitempty"`
	Summary     []KV              `json:"summary"`
	Sections    []Section         `json:"sections,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Owners      []Owner           `json:"owners,omitempty"`
	Conditions  []Condition       `json:"conditions,omitempty"`
	Containers  []Container       `json:"containers,omitempty"`
	Related     []Related         `json:"related,omitempty"`
	Events      []Event           `json:"events"`
	// EventsError says why events could not be read (RBAC, timeout); the
	// rest of the description is still complete.
	EventsError string `json:"eventsError,omitempty"`
	// Masked is set for Secrets: their values are never shown.
	Masked bool `json:"masked,omitempty"`
}

const (
	maxAnnotation = 300 // longer values are cut; YAML has them whole
	maxRelated    = 50
)

// Describe builds the describe view of one object: identity, status, the
// facts that matter for its kind, conditions, owners, related pods and the
// events about it. The raw object is available as YAML.
func (e *Explorer) Describe(ctx context.Context, typ, namespace, name string) (*Description, error) {
	rt, obj, err := e.Object(ctx, typ, namespace, name)
	if err != nil {
		return nil, err
	}
	u := unstructured.Unstructured{Object: obj}
	d := &Description{
		Type: rt, Name: u.GetName(), Namespace: u.GetNamespace(),
		APIVersion: u.GetAPIVersion(), Events: []Event{}, Masked: IsSecret(rt),
	}
	if t := u.GetCreationTimestamp(); !t.IsZero() {
		d.CreatedAt = t.UTC().Format(time.RFC3339)
	}
	d.Labels = u.GetLabels()
	d.Annotations = map[string]string{}
	for k, v := range u.GetAnnotations() {
		if len(v) > maxAnnotation {
			v = v[:maxAnnotation] + "…"
		}
		d.Annotations[k] = v
	}
	if len(d.Annotations) == 0 {
		d.Annotations = nil
	}
	for _, o := range u.GetOwnerReferences() {
		d.Owners = append(d.Owners, Owner{Kind: o.Kind, Name: o.Name, Controller: o.Controller != nil && *o.Controller})
	}
	d.Conditions = conditions(obj)

	d.kindFacts(rt, obj)
	d.genericSpec(obj)

	if sel := selectorOf(rt, obj); sel != "" && d.Namespace != "" {
		d.Related = e.relatedPods(ctx, d.Namespace, sel)
	}
	evs, err := e.be.ObjectEvents(ctx, d.Namespace, rt.Kind, d.Name)
	if err != nil {
		d.EventsError = err.Error()
	} else if len(evs) > 0 {
		d.Events = evs
	}
	return d, nil
}

func (d *Description) add(k, v string) {
	if v != "" {
		d.Summary = append(d.Summary, KV{k, v})
	}
}

func (d *Description) section(title string, rows []KV) {
	if len(rows) > 0 {
		d.Sections = append(d.Sections, Section{title, rows})
	}
}

func str(obj map[string]any, path ...string) string {
	v, _, _ := unstructured.NestedString(obj, path...)
	return v
}

func num(obj map[string]any, path ...string) (int64, bool) {
	v, found, err := unstructured.NestedFieldNoCopy(obj, path...)
	if !found || err != nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

func numStr(obj map[string]any, path ...string) string {
	if n, ok := num(obj, path...); ok {
		return fmt.Sprint(n)
	}
	return ""
}

func strMap(obj map[string]any, path ...string) map[string]string {
	m, _, _ := unstructured.NestedStringMap(obj, path...)
	return m
}

func slice(obj map[string]any, path ...string) []map[string]any {
	v, _, _ := unstructured.NestedSlice(obj, path...)
	var out []map[string]any
	for _, x := range v {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func sortedKV(m map[string]string) []KV {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]KV, 0, len(keys))
	for _, k := range keys {
		out = append(out, KV{k, m[k]})
	}
	return out
}

func conditions(obj map[string]any) []Condition {
	var out []Condition
	for _, c := range slice(obj, "status", "conditions") {
		since := str(c, "lastTransitionTime")
		if since == "" {
			since = str(c, "lastUpdateTime")
		}
		out = append(out, Condition{
			Type: str(c, "type"), Status: str(c, "status"), Reason: str(c, "reason"),
			Message: str(c, "message"), Since: since,
		})
	}
	return out
}

// selectorOf returns the label selector that finds an object's pods.
func selectorOf(rt ResourceType, obj map[string]any) string {
	if rt.Group == "" && rt.Kind == "Service" {
		if m := strMap(obj, "spec", "selector"); len(m) > 0 {
			return labels.SelectorFromSet(m).String()
		}
		return ""
	}
	switch rt.Kind {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "ReplicationController":
	default:
		return ""
	}
	if m := strMap(obj, "spec", "selector", "matchLabels"); len(m) > 0 {
		return labels.SelectorFromSet(m).String()
	}
	if m := strMap(obj, "spec", "selector"); len(m) > 0 && rt.Kind == "ReplicationController" {
		return labels.SelectorFromSet(m).String()
	}
	return ""
}

func (e *Explorer) relatedPods(ctx context.Context, ns, selector string) []Related {
	types, err := e.Types(ctx)
	if err != nil {
		return nil
	}
	pods, err := resolve(types, "pods")
	if err != nil {
		return nil
	}
	t, err := e.be.List(ctx, pods, ListOptions{Namespace: ns, LabelSelector: selector, Limit: maxRelated})
	if err != nil {
		return nil
	}
	status := -1
	for i, c := range t.Columns {
		if c.Name == "Status" {
			status = i
		}
	}
	out := make([]Related, 0, len(t.Rows))
	for _, r := range t.Rows {
		rel := Related{TypeID: pods.ID, Kind: "Pod", Namespace: r.Namespace, Name: r.Name}
		if rel.Namespace == "" {
			rel.Namespace = ns
		}
		if status >= 0 && status < len(r.Cells) {
			rel.Status, _ = r.Cells[status].(string)
		}
		out = append(out, rel)
	}
	return out
}

// kindFacts adds what matters for the common kinds.
func (d *Description) kindFacts(rt ResourceType, obj map[string]any) {
	core := rt.Group == ""
	switch {
	case core && rt.Kind == "Pod":
		d.podFacts(obj)
	case core && rt.Kind == "Node":
		d.nodeFacts(obj)
	case core && rt.Kind == "Service":
		d.serviceFacts(obj)
	case core && rt.Kind == "Namespace":
		d.add("Phase", str(obj, "status", "phase"))
	case core && rt.Kind == "PersistentVolumeClaim":
		d.add("Phase", str(obj, "status", "phase"))
		d.add("Storage class", str(obj, "spec", "storageClassName"))
		d.add("Volume", str(obj, "spec", "volumeName"))
		d.add("Capacity", str(obj, "status", "capacity", "storage"))
		d.add("Requested", str(obj, "spec", "resources", "requests", "storage"))
		if m, ok, _ := unstructured.NestedStringSlice(obj, "spec", "accessModes"); ok {
			d.add("Access modes", strings.Join(m, ", "))
		}
	case core && rt.Kind == "ConfigMap":
		var rows []KV
		for k, v := range strMap(obj, "data") {
			rows = append(rows, KV{k, fmt.Sprintf("%d bytes", len(v))})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
		d.section("Data keys", rows)
	case core && rt.Kind == "Secret":
		d.add("Type", str(obj, "type"))
		var rows []KV
		for k, v := range strMap(obj, "data") {
			rows = append(rows, KV{k, v}) // already "<masked: N bytes>"
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
		d.section("Data keys (values are never shown)", rows)
	case rt.Kind == "Deployment" || rt.Kind == "StatefulSet" || rt.Kind == "ReplicaSet" || rt.Kind == "DaemonSet" || rt.Kind == "ReplicationController":
		d.workloadFacts(rt, obj)
	case rt.Kind == "Job":
		d.add("Completions", numStr(obj, "spec", "completions"))
		d.add("Parallelism", numStr(obj, "spec", "parallelism"))
		d.add("Active / succeeded / failed", fmt.Sprintf("%s / %s / %s", or0(numStr(obj, "status", "active")), or0(numStr(obj, "status", "succeeded")), or0(numStr(obj, "status", "failed"))))
		d.add("Backoff limit", numStr(obj, "spec", "backoffLimit"))
	case rt.Kind == "CronJob":
		d.add("Schedule", str(obj, "spec", "schedule"))
		if s, ok, _ := unstructured.NestedBool(obj, "spec", "suspend"); ok {
			d.add("Suspended", fmt.Sprint(s))
		}
		d.add("Last schedule", str(obj, "status", "lastScheduleTime"))
	case rt.Kind == "Ingress":
		d.add("Class", str(obj, "spec", "ingressClassName"))
		var rows []KV
		for _, r := range slice(obj, "spec", "rules") {
			host := str(r, "host")
			if host == "" {
				host = "*"
			}
			for _, p := range slice(r, "http", "paths") {
				rows = append(rows, KV{host + str(p, "path"), str(p, "backend", "service", "name") + ":" + or0(numStr(p, "backend", "service", "port", "number")+str(p, "backend", "service", "port", "name"))})
			}
		}
		d.section("Rules", rows)
	}
}

func or0(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func (d *Description) workloadFacts(rt ResourceType, obj map[string]any) {
	if rt.Kind != "DaemonSet" {
		d.add("Replicas", fmt.Sprintf("%s desired · %s ready · %s available · %s updated",
			or0(numStr(obj, "spec", "replicas")), or0(numStr(obj, "status", "readyReplicas")),
			or0(numStr(obj, "status", "availableReplicas")), or0(numStr(obj, "status", "updatedReplicas"))))
	} else {
		d.add("Pods", fmt.Sprintf("%s desired · %s ready · %s available",
			or0(numStr(obj, "status", "desiredNumberScheduled")), or0(numStr(obj, "status", "numberReady")), or0(numStr(obj, "status", "numberAvailable"))))
	}
	d.add("Strategy", firstNonEmpty(str(obj, "spec", "strategy", "type"), str(obj, "spec", "updateStrategy", "type")))
	if m := strMap(obj, "spec", "selector", "matchLabels"); len(m) > 0 {
		d.add("Selector", labels.SelectorFromSet(m).String())
	}
	var rows []KV
	for _, c := range slice(obj, "spec", "template", "spec", "containers") {
		rows = append(rows, KV{str(c, "name"), str(c, "image")})
	}
	d.section("Containers", rows)
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func (d *Description) serviceFacts(obj map[string]any) {
	d.add("Type", str(obj, "spec", "type"))
	d.add("Cluster IP", str(obj, "spec", "clusterIP"))
	if ips, ok, _ := unstructured.NestedStringSlice(obj, "spec", "externalIPs"); ok {
		d.add("External IPs", strings.Join(ips, ", "))
	}
	d.add("External name", str(obj, "spec", "externalName"))
	for _, in := range slice(obj, "status", "loadBalancer", "ingress") {
		d.add("Load balancer", firstNonEmpty(str(in, "hostname"), str(in, "ip")))
	}
	if m := strMap(obj, "spec", "selector"); len(m) > 0 {
		d.add("Selector", labels.SelectorFromSet(m).String())
	}
	var rows []KV
	for _, p := range slice(obj, "spec", "ports") {
		v := fmt.Sprintf("%s → %s/%s", numStr(p, "port"), firstNonEmpty(numStr(p, "targetPort"), str(p, "targetPort"), numStr(p, "port")), or("TCP", str(p, "protocol")))
		if np := numStr(p, "nodePort"); np != "" {
			v += " (node port " + np + ")"
		}
		rows = append(rows, KV{firstNonEmpty(str(p, "name"), "port"), v})
	}
	d.section("Ports", rows)
}

func or(def, s string) string {
	if s == "" {
		return def
	}
	return s
}

func (d *Description) nodeFacts(obj map[string]any) {
	d.add("Kubelet", str(obj, "status", "nodeInfo", "kubeletVersion"))
	d.add("OS", strings.TrimSpace(str(obj, "status", "nodeInfo", "osImage")+" · "+str(obj, "status", "nodeInfo", "kernelVersion")))
	d.add("Container runtime", str(obj, "status", "nodeInfo", "containerRuntimeVersion"))
	d.add("Architecture", str(obj, "status", "nodeInfo", "architecture"))
	d.add("Provider ID", str(obj, "spec", "providerID"))
	if u, ok, _ := unstructured.NestedBool(obj, "spec", "unschedulable"); ok && u {
		d.add("Schedulable", "no (cordoned)")
	}
	var addr []KV
	for _, a := range slice(obj, "status", "addresses") {
		addr = append(addr, KV{str(a, "type"), str(a, "address")})
	}
	d.section("Addresses", addr)
	var taints []KV
	for _, t := range slice(obj, "spec", "taints") {
		taints = append(taints, KV{str(t, "key"), strings.TrimPrefix(str(t, "value")+":"+str(t, "effect"), ":")})
	}
	d.section("Taints", taints)
	d.section("Capacity", sortedKV(strMap(obj, "status", "capacity")))
	d.section("Allocatable", sortedKV(strMap(obj, "status", "allocatable")))
}

func (d *Description) podFacts(obj map[string]any) {
	d.add("Phase", str(obj, "status", "phase"))
	if r := str(obj, "status", "reason"); r != "" {
		d.add("Reason", r+": "+str(obj, "status", "message"))
	}
	d.add("Node", str(obj, "spec", "nodeName"))
	d.add("Pod IP", str(obj, "status", "podIP"))
	d.add("Host IP", str(obj, "status", "hostIP"))
	d.add("QoS class", str(obj, "status", "qosClass"))
	d.add("Service account", str(obj, "spec", "serviceAccountName"))
	d.add("Started", str(obj, "status", "startTime"))

	statuses := map[string]map[string]any{}
	for _, key := range []string{"containerStatuses", "initContainerStatuses", "ephemeralContainerStatuses"} {
		for _, s := range slice(obj, "status", key) {
			statuses[key+"/"+str(s, "name")] = s
		}
	}
	for _, g := range []struct {
		spec, status string
		init         bool
	}{{"initContainers", "initContainerStatuses", true}, {"containers", "containerStatuses", false}, {"ephemeralContainers", "ephemeralContainerStatuses", false}} {
		for _, c := range slice(obj, "spec", g.spec) {
			ct := Container{Name: str(c, "name"), Image: str(c, "image"), Init: g.init}
			var ports []string
			for _, p := range slice(c, "ports") {
				ports = append(ports, fmt.Sprintf("%s/%s", numStr(p, "containerPort"), or("TCP", str(p, "protocol"))))
			}
			ct.Ports = strings.Join(ports, ", ")
			ct.Resources = resourcesOf(c)
			if s := statuses[g.status+"/"+ct.Name]; s != nil {
				ct.Image = firstNonEmpty(ct.Image, str(s, "image"))
				ct.Ready, _, _ = unstructured.NestedBool(s, "ready")
				ct.Restarts, _ = num(s, "restartCount")
				ct.State, ct.Reason = stateOf(s, "state")
				if _, r := stateOf(s, "lastState"); r != "" {
					ct.LastTermination = r
					if code, ok := num(s, "lastState", "terminated", "exitCode"); ok {
						ct.LastTermination += fmt.Sprintf(" (exit code %d)", code)
					}
				}
			}
			d.Containers = append(d.Containers, ct)
		}
	}
	var vols []KV
	for _, v := range slice(obj, "spec", "volumes") {
		kind := ""
		for k := range v {
			if k != "name" {
				kind = k
			}
		}
		vols = append(vols, KV{str(v, "name"), kind})
	}
	d.section("Volumes", vols)
	if m := strMap(obj, "spec", "nodeSelector"); len(m) > 0 {
		d.section("Node selector", sortedKV(m))
	}
}

func resourcesOf(c map[string]any) string {
	var parts []string
	for _, kind := range []string{"requests", "limits"} {
		m := strMap(c, "resources", kind)
		if len(m) == 0 {
			continue
		}
		var kv []string
		for _, e := range sortedKV(m) {
			kv = append(kv, e.Key+" "+e.Value)
		}
		parts = append(parts, kind+": "+strings.Join(kv, ", "))
	}
	return strings.Join(parts, " · ")
}

// stateOf summarises a container state (running, waiting, terminated).
func stateOf(s map[string]any, key string) (state, reason string) {
	st, _, _ := unstructured.NestedMap(s, key)
	for _, k := range []string{"running", "waiting", "terminated"} {
		if v, ok := st[k]; ok {
			state = k
			if m, ok := v.(map[string]any); ok {
				reason = str(m, "reason")
			}
			return
		}
	}
	return
}

// genericSpec lists the top-level scalar fields of spec and status, so a
// custom resource shows something useful without a kind-specific view.
func (d *Description) genericSpec(obj map[string]any) {
	for _, top := range []string{"spec", "status"} {
		m, ok := obj[top].(map[string]any)
		if !ok {
			continue
		}
		var rows []KV
		for k, v := range m {
			switch x := v.(type) {
			case string:
				if x != "" && len(x) <= 200 {
					rows = append(rows, KV{k, x})
				}
			case bool, int64, int32, int, float64:
				rows = append(rows, KV{k, fmt.Sprint(x)})
			}
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
		if len(rows) > 0 {
			d.section(strings.ToUpper(top[:1])+top[1:]+" fields", rows)
		}
	}
}
