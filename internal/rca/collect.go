package rca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// Source is what the collector reads from: the inspector gives the
// read-only clientset, the clock and container logs.
type Source interface {
	Clientset() kubernetes.Interface
	Logs(ctx context.Context, r inspect.LogRequest) (string, error)
	Events(ctx context.Context, f inspect.EventFilter) ([]inspect.EventInfo, error)
}

// ErrNotFound is returned when the target does not exist.
var ErrNotFound = errors.New("workload not found")

// maxPods is how many failing pods have their logs read.
const maxPods = 3

// workload is the resolved target: its pod template, pods and history.
type workload struct {
	kind, name, namespace string
	// ctrlKind/ctrlName is the controller fixes act on (the Deployment
	// behind a Pod target).
	ctrlKind, ctrlName string
	template           corev1.PodTemplateSpec
	pods               []corev1.Pod
	status             *WorkloadStatus
	rollout            *Rollout
	// objects are Kind/name pairs whose events belong to this workload.
	objects  map[string]bool
	selector labels.Selector
}

// NormalizeKind maps kubectl-style kind names (deploy, sts, po, ...) to a
// Kind. It returns "" for an unknown kind.
func NormalizeKind(k string) string {
	switch strings.ToLower(k) {
	case "deployment", "deployments", "deploy":
		return "Deployment"
	case "statefulset", "statefulsets", "sts":
		return "StatefulSet"
	case "daemonset", "daemonsets", "ds":
		return "DaemonSet"
	case "job", "jobs":
		return "Job"
	case "cronjob", "cronjobs", "cj":
		return "CronJob"
	case "pod", "pods", "po":
		return "Pod"
	case "":
		return ""
	}
	return ""
}

// ParseTarget reads "namespace/name", "namespace/kind/name" or
// "kind/name" (namespace from defaultNS).
func ParseTarget(s, defaultNS string) (Target, error) {
	parts := strings.Split(strings.Trim(s, "/"), "/")
	t := Target{Namespace: defaultNS}
	switch len(parts) {
	case 1:
		t.Name = parts[0]
	case 2:
		if k := NormalizeKind(parts[0]); k != "" {
			t.Kind, t.Name = k, parts[1]
		} else {
			t.Namespace, t.Name = parts[0], parts[1]
		}
	case 3:
		t.Namespace, t.Name = parts[0], parts[2]
		if t.Kind = NormalizeKind(parts[1]); t.Kind == "" {
			return t, fmt.Errorf("unknown kind %q (use deployment, statefulset, daemonset, job, cronjob or pod)", parts[1])
		}
	default:
		return t, fmt.Errorf("expected <namespace>/<name> or <namespace>/<kind>/<name>, got %q", s)
	}
	if t.Name == "" {
		return t, fmt.Errorf("missing workload name in %q", s)
	}
	if t.Namespace == "" {
		t.Namespace = "default"
	}
	return t, nil
}

// resolve finds the workload. With no kind it tries each kind in turn.
func resolve(ctx context.Context, cs kubernetes.Interface, t Target) (*workload, error) {
	kinds := []string{"Deployment", "StatefulSet", "DaemonSet", "CronJob", "Job", "Pod"}
	if t.Kind != "" {
		kinds = []string{t.Kind}
	}
	for _, k := range kinds {
		w, err := resolveKind(ctx, cs, k, t.Namespace, t.Name)
		if err == nil {
			return w, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	what := "workload"
	if t.Kind != "" {
		what = t.Kind
	}
	return nil, fmt.Errorf("%w: no %s %s in namespace %s", ErrNotFound, what, t.Name, t.Namespace)
}

func resolveKind(ctx context.Context, cs kubernetes.Interface, kind, ns, name string) (*workload, error) {
	get := metav1.GetOptions{}
	w := &workload{kind: kind, name: name, namespace: ns, ctrlKind: kind, ctrlName: name, objects: map[string]bool{kind + "/" + name: true}}
	switch kind {
	case "Deployment":
		d, err := cs.AppsV1().Deployments(ns).Get(ctx, name, get)
		if err != nil {
			return nil, err
		}
		w.template = d.Spec.Template
		w.status = deploymentStatus(d)
		rss, err := cs.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
		if err != nil && !apierrors.IsForbidden(err) {
			return nil, err
		}
		owned := map[string]bool{}
		var mine []appsv1.ReplicaSet
		if rss != nil {
			for _, rs := range rss.Items {
				if ownedBy(rs.OwnerReferences, "Deployment", name) {
					owned[rs.Name] = true
					w.objects["ReplicaSet/"+rs.Name] = true
					mine = append(mine, rs)
				}
			}
		}
		w.rollout = replicaSetRollout(d, mine)
		pods, err := listPods(ctx, cs, ns, func(p *corev1.Pod) bool {
			for _, o := range p.OwnerReferences {
				if o.Kind == "ReplicaSet" && owned[o.Name] {
					return true
				}
			}
			return false
		})
		if err != nil {
			return nil, err
		}
		w.pods = pods
		if s, err := metav1.LabelSelectorAsSelector(d.Spec.Selector); err == nil {
			w.selector = s
		}
	case "StatefulSet", "DaemonSet":
		var current string
		var sel *metav1.LabelSelector
		if kind == "StatefulSet" {
			s, err := cs.AppsV1().StatefulSets(ns).Get(ctx, name, get)
			if err != nil {
				return nil, err
			}
			w.template, current, sel = s.Spec.Template, s.Status.UpdateRevision, s.Spec.Selector
			desired := int32(1)
			if s.Spec.Replicas != nil {
				desired = *s.Spec.Replicas
			}
			w.status = &WorkloadStatus{Desired: desired, Ready: s.Status.ReadyReplicas, Updated: s.Status.UpdatedReplicas, Available: s.Status.AvailableReplicas}
		} else {
			d, err := cs.AppsV1().DaemonSets(ns).Get(ctx, name, get)
			if err != nil {
				return nil, err
			}
			w.template, sel = d.Spec.Template, d.Spec.Selector
			w.status = &WorkloadStatus{Desired: d.Status.DesiredNumberScheduled, Ready: d.Status.NumberReady, Updated: d.Status.UpdatedNumberScheduled, Available: d.Status.NumberAvailable}
		}
		crs, err := cs.AppsV1().ControllerRevisions(ns).List(ctx, metav1.ListOptions{})
		if err == nil {
			var mine []appsv1.ControllerRevision
			for _, cr := range crs.Items {
				if ownedBy(cr.OwnerReferences, kind, name) {
					mine = append(mine, cr)
				}
			}
			w.rollout = controllerRevisionRollout(mine, current)
		}
		pods, err := listPods(ctx, cs, ns, func(p *corev1.Pod) bool { return ownedBy(p.OwnerReferences, kind, name) })
		if err != nil {
			return nil, err
		}
		w.pods = pods
		if s, err := metav1.LabelSelectorAsSelector(sel); err == nil {
			w.selector = s
		}
	case "CronJob":
		c, err := cs.BatchV1().CronJobs(ns).Get(ctx, name, get)
		if err != nil {
			return nil, err
		}
		w.template = c.Spec.JobTemplate.Spec.Template
		jobs, err := cs.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		var latest *batchv1.Job
		for i := range jobs.Items {
			j := &jobs.Items[i]
			if ownedBy(j.OwnerReferences, "CronJob", name) && (latest == nil || j.CreationTimestamp.After(latest.CreationTimestamp.Time)) {
				latest = j
			}
		}
		if latest != nil {
			w.objects["Job/"+latest.Name] = true
			w.status = jobStatus(latest)
			w.pods, err = listPods(ctx, cs, ns, func(p *corev1.Pod) bool { return ownedBy(p.OwnerReferences, "Job", latest.Name) })
			if err != nil {
				return nil, err
			}
		}
	case "Job":
		j, err := cs.BatchV1().Jobs(ns).Get(ctx, name, get)
		if err != nil {
			return nil, err
		}
		w.template = j.Spec.Template
		w.status = jobStatus(j)
		w.pods, err = listPods(ctx, cs, ns, func(p *corev1.Pod) bool { return ownedBy(p.OwnerReferences, "Job", name) })
		if err != nil {
			return nil, err
		}
	case "Pod":
		p, err := cs.CoreV1().Pods(ns).Get(ctx, name, get)
		if err != nil {
			return nil, err
		}
		// Diagnose the pod, but with its controller's rollout history.
		if ck, cn := controllerOf(ctx, cs, p); ck != "" {
			if parent, err := resolveKind(ctx, cs, ck, ns, cn); err == nil {
				parent.kind, parent.name = "Pod", name
				parent.pods = []corev1.Pod{*p}
				parent.objects["Pod/"+name] = true
				return parent, nil
			}
		}
		w.template = corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: p.Labels}, Spec: p.Spec}
		w.pods = []corev1.Pod{*p}
	default:
		return nil, fmt.Errorf("cannot diagnose kind %q", kind)
	}
	for i := range w.pods {
		w.objects["Pod/"+w.pods[i].Name] = true
	}
	return w, nil
}

func listPods(ctx context.Context, cs kubernetes.Interface, ns string, keep func(*corev1.Pod) bool) ([]corev1.Pod, error) {
	l, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	var out []corev1.Pod
	for i := range l.Items {
		if keep(&l.Items[i]) {
			out = append(out, l.Items[i])
		}
	}
	return out, nil
}

func ownedBy(refs []metav1.OwnerReference, kind, name string) bool {
	return ownerName(refs, kind) == name
}

func ownerName(refs []metav1.OwnerReference, kind string) string {
	for _, o := range refs {
		if o.Kind == kind {
			return o.Name
		}
	}
	return ""
}

func deploymentStatus(d *appsv1.Deployment) *WorkloadStatus {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	s := &WorkloadStatus{Desired: desired, Ready: d.Status.ReadyReplicas, Updated: d.Status.UpdatedReplicas, Available: d.Status.AvailableReplicas}
	for _, c := range d.Status.Conditions {
		if c.Status == corev1.ConditionTrue && c.Type != appsv1.DeploymentReplicaFailure {
			continue
		}
		line := fmt.Sprintf("%s=%s", c.Type, c.Status)
		if c.Reason != "" {
			line += " " + c.Reason
		}
		if c.Message != "" {
			line += ": " + c.Message
		}
		s.Conditions = append(s.Conditions, line)
	}
	return s
}

func jobStatus(j *batchv1.Job) *WorkloadStatus {
	s := &WorkloadStatus{Ready: j.Status.Active, Available: j.Status.Succeeded}
	if j.Spec.Completions != nil {
		s.Desired = *j.Spec.Completions
	}
	for _, c := range j.Status.Conditions {
		if c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobFailed || c.Type == batchv1.JobComplete) {
			s.Conditions = append(s.Conditions, fmt.Sprintf("%s %s: %s", c.Type, c.Reason, c.Message))
		}
	}
	if j.Status.Failed > 0 {
		s.Conditions = append(s.Conditions, fmt.Sprintf("%d failed pods", j.Status.Failed))
	}
	return s
}

// ---- rollout history -------------------------------------------------------

const revisionAnnotation = "deployment.kubernetes.io/revision"

func replicaSetRollout(d *appsv1.Deployment, rss []appsv1.ReplicaSet) *Rollout {
	if len(rss) == 0 {
		return nil
	}
	type rev struct {
		r   Revision
		tpl corev1.PodTemplateSpec
	}
	revs := make([]rev, 0, len(rss))
	for _, rs := range rss {
		n, _ := strconv.ParseInt(rs.Annotations[revisionAnnotation], 10, 64)
		revs = append(revs, rev{r: Revision{
			Number: n, Name: rs.Name, CreatedAt: rs.CreationTimestamp.Time.UTC(), Images: images(rs.Spec.Template.Spec),
			Replicas: rs.Status.Replicas, Ready: rs.Status.ReadyReplicas, ChangeCause: rs.Annotations["kubernetes.io/change-cause"],
		}, tpl: rs.Spec.Template})
	}
	sort.Slice(revs, func(i, j int) bool { return revs[i].r.Number > revs[j].r.Number })
	cur := 0
	if want, err := strconv.ParseInt(d.Annotations[revisionAnnotation], 10, 64); err == nil {
		for i := range revs {
			if revs[i].r.Number == want {
				cur = i
			}
		}
	}
	ro := &Rollout{Current: revs[cur].r}
	for _, r := range revs {
		ro.History = append(ro.History, r.r)
	}
	if cur+1 < len(revs) {
		p := revs[cur+1].r
		ro.Previous = &p
		ro.Changes = diffTemplates(revs[cur+1].tpl, revs[cur].tpl)
	}
	return ro
}

func controllerRevisionRollout(crs []appsv1.ControllerRevision, current string) *Rollout {
	if len(crs) == 0 {
		return nil
	}
	type rev struct {
		r   Revision
		tpl corev1.PodTemplateSpec
	}
	var revs []rev
	for _, cr := range crs {
		var data struct {
			Spec struct {
				Template corev1.PodTemplateSpec `json:"template"`
			} `json:"spec"`
		}
		_ = json.Unmarshal(cr.Data.Raw, &data)
		revs = append(revs, rev{r: Revision{Number: cr.Revision, Name: cr.Name, CreatedAt: cr.CreationTimestamp.Time.UTC(), Images: images(data.Spec.Template.Spec)}, tpl: data.Spec.Template})
	}
	sort.Slice(revs, func(i, j int) bool { return revs[i].r.Number > revs[j].r.Number })
	cur := 0
	for i := range revs {
		if revs[i].r.Name == current {
			cur = i
		}
	}
	ro := &Rollout{Current: revs[cur].r}
	for _, r := range revs {
		ro.History = append(ro.History, r.r)
	}
	if cur+1 < len(revs) {
		p := revs[cur+1].r
		ro.Previous = &p
		ro.Changes = diffTemplates(revs[cur+1].tpl, revs[cur].tpl)
	}
	return ro
}

func images(s corev1.PodSpec) []string {
	out := []string{}
	for _, c := range s.Containers {
		out = append(out, c.Image)
	}
	return out
}

// ---- related objects -------------------------------------------------------

type collector struct {
	src    Source
	cs     kubernetes.Interface
	rep    *Report
	w      *workload
	slices map[string][2]int
	nsSvcs map[string][]corev1.Service
}

func (c *collector) note(format string, a ...any) {
	n := fmt.Sprintf(format, a...)
	for _, x := range c.rep.Notes {
		if x == n {
			return
		}
	}
	c.rep.Notes = append(c.rep.Notes, n)
}

// readErr records a permission problem as a note and reports whether the
// error was one.
func (c *collector) readErr(what string, err error) bool {
	if err == nil {
		return false
	}
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		c.note("no permission to read %s; that evidence is missing", what)
	} else {
		c.note("could not read %s: %v", what, err)
	}
	return true
}

func (c *collector) services(ctx context.Context, ns string) []corev1.Service {
	if c.nsSvcs == nil {
		c.nsSvcs = map[string][]corev1.Service{}
	}
	if s, ok := c.nsSvcs[ns]; ok {
		return s
	}
	l, err := c.cs.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
	if c.readErr("services in "+ns, err) {
		c.nsSvcs[ns] = nil
		return nil
	}
	c.nsSvcs[ns] = l.Items
	return l.Items
}

// endpoints counts ready and not-ready endpoints per Service.
func (c *collector) endpoints(ctx context.Context, ns, svc string) (ready, notReady int) {
	if c.slices == nil {
		c.slices = map[string][2]int{}
	}
	key := ns + "/" + svc
	if v, ok := c.slices[key]; ok {
		return v[0], v[1]
	}
	l, err := c.cs.DiscoveryV1().EndpointSlices(ns).List(ctx, metav1.ListOptions{LabelSelector: discoveryv1.LabelServiceName + "=" + svc})
	if c.readErr("endpointslices in "+ns, err) {
		return 0, 0
	}
	for _, s := range l.Items {
		if s.Labels[discoveryv1.LabelServiceName] != svc {
			continue
		}
		for _, e := range s.Endpoints {
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				ready++
			} else {
				notReady++
			}
		}
	}
	c.slices[key] = [2]int{ready, notReady}
	return ready, notReady
}

func (c *collector) serviceRef(ctx context.Context, s *corev1.Service, selects bool) ServiceRef {
	var ports []string
	for _, p := range s.Spec.Ports {
		ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
	}
	r, nr := c.endpoints(ctx, s.Namespace, s.Name)
	if s.Spec.Type == corev1.ServiceTypeExternalName {
		ports = append(ports, "ExternalName "+s.Spec.ExternalName)
	}
	return ServiceRef{Name: s.Name, Namespace: s.Namespace, Ports: strings.Join(ports, ","), Ready: r, NotReady: nr, Selects: selects}
}

func (c *collector) related(ctx context.Context) {
	w, ns := c.w, c.w.namespace
	rel := &c.rep.Evidence.Related
	tplLabels := labels.Set(w.template.Labels)

	// Services that select the workload's pods.
	svcs := c.services(ctx, ns)
	for i := range svcs {
		s := &svcs[i]
		if len(s.Spec.Selector) > 0 && labels.SelectorFromSet(s.Spec.Selector).Matches(tplLabels) {
			rel.Services = append(rel.Services, c.serviceRef(ctx, s, true))
		}
	}

	// ConfigMaps and Secrets the pod template references.
	cms, secrets := references(w.template.Spec)
	for _, name := range sortedKeys(cms) {
		rel.ConfigMaps = append(rel.ConfigMaps, c.configMap(ctx, ns, name, cms[name]))
	}
	for _, name := range sortedKeys(secrets) {
		rel.Secrets = append(rel.Secrets, c.secret(ctx, ns, name, secrets[name]))
	}

	// Volume claims.
	for _, v := range w.template.Spec.Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		cr := ClaimRef{Name: v.PersistentVolumeClaim.ClaimName}
		pvc, err := c.cs.CoreV1().PersistentVolumeClaims(ns).Get(ctx, cr.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			cr.Phase = "Missing"
		case c.readErr("persistentvolumeclaims", err):
			continue
		default:
			cr.Phase, cr.Volume = string(pvc.Status.Phase), pvc.Spec.VolumeName
			if pvc.Spec.StorageClassName != nil {
				cr.StorageClass = *pvc.Spec.StorageClassName
			}
			c.w.objects["PersistentVolumeClaim/"+cr.Name] = true
		}
		rel.Claims = append(rel.Claims, cr)
	}

	// Nodes the pods run on.
	seen := map[string]bool{}
	for _, p := range w.pods {
		n := p.Spec.NodeName
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		node, err := c.cs.CoreV1().Nodes().Get(ctx, n, metav1.GetOptions{})
		if c.readErr("nodes", err) {
			continue
		}
		rel.Nodes = append(rel.Nodes, inspect.NodeInfoOf(node))
	}
}

// keyRefs maps object names to the keys referenced (nil set = whole object).
type keyRefs map[string]map[string]bool

func (k keyRefs) add(name, key string) {
	if name == "" {
		return
	}
	if k[name] == nil {
		k[name] = map[string]bool{}
	}
	if key != "" {
		k[name][key] = true
	}
}

func references(s corev1.PodSpec) (cms, secrets keyRefs) {
	cms, secrets = keyRefs{}, keyRefs{}
	for _, c := range append(append([]corev1.Container{}, s.InitContainers...), s.Containers...) {
		for _, e := range c.Env {
			if e.ValueFrom == nil {
				continue
			}
			if r := e.ValueFrom.ConfigMapKeyRef; r != nil && (r.Optional == nil || !*r.Optional) {
				cms.add(r.Name, r.Key)
			}
			if r := e.ValueFrom.SecretKeyRef; r != nil && (r.Optional == nil || !*r.Optional) {
				secrets.add(r.Name, r.Key)
			}
		}
		for _, e := range c.EnvFrom {
			if e.ConfigMapRef != nil {
				cms.add(e.ConfigMapRef.Name, "")
			}
			if e.SecretRef != nil {
				secrets.add(e.SecretRef.Name, "")
			}
		}
	}
	for _, v := range s.Volumes {
		if v.ConfigMap != nil {
			cms.add(v.ConfigMap.Name, "")
		}
		if v.Secret != nil {
			secrets.add(v.Secret.SecretName, "")
		}
		if v.Projected != nil {
			for _, src := range v.Projected.Sources {
				if src.ConfigMap != nil {
					cms.add(src.ConfigMap.Name, "")
				}
				if src.Secret != nil {
					secrets.add(src.Secret.Name, "")
				}
			}
		}
	}
	for _, ps := range s.ImagePullSecrets {
		secrets.add(ps.Name, "")
	}
	return cms, secrets
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c *collector) configMap(ctx context.Context, ns, name string, want map[string]bool) ConfigMapRef {
	r := ConfigMapRef{Name: name}
	cm, err := c.cs.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		r.Missing = sortedKeys(want)
		return r
	}
	if c.readErr("configmaps", err) {
		r.Exists = true // unknown; do not claim it is missing
		return r
	}
	r.Exists = true
	r.UpdatedAt = cm.CreationTimestamp.Time.UTC()
	for _, mf := range cm.ManagedFields {
		if mf.Time != nil && mf.Time.After(r.UpdatedAt) {
			r.UpdatedAt = mf.Time.Time.UTC()
		}
	}
	r.Values = map[string]string{}
	for k, v := range cm.Data {
		r.Keys = append(r.Keys, k)
		if len(r.Values) < 30 && len(v) <= 200 && !strings.Contains(v, "\n") {
			r.Values[k] = maskValue(k, v)
		}
	}
	for k := range cm.BinaryData {
		r.Keys = append(r.Keys, k)
	}
	sort.Strings(r.Keys)
	for k := range want {
		if !contains(r.Keys, k) {
			r.Missing = append(r.Missing, k)
		}
	}
	sort.Strings(r.Missing)
	c.w.objects["ConfigMap/"+name] = true
	return r
}

// secret reads only the names of a Secret's keys. The values are dropped
// as soon as the response is decoded and never enter the report.
func (c *collector) secret(ctx context.Context, ns, name string, want map[string]bool) SecretRef {
	r := SecretRef{Name: name}
	s, err := c.cs.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		r.Missing = sortedKeys(want)
		return r
	}
	if err != nil {
		// Reading Secrets is often not allowed; that is fine.
		r.Exists = true
		return r
	}
	r.Exists, r.Readable = true, true
	for k := range s.Data {
		r.Keys = append(r.Keys, k)
	}
	for k := range s.StringData {
		r.Keys = append(r.Keys, k)
	}
	s.Data, s.StringData = nil, nil
	sort.Strings(r.Keys)
	for k := range want {
		if !contains(r.Keys, k) {
			r.Missing = append(r.Missing, k)
		}
	}
	sort.Strings(r.Missing)
	return r
}

// lookupHost resolves a host name against the cluster's Services.
func (c *collector) lookupHost(ctx context.Context, host, port string) HostRef {
	h := HostRef{Host: host, Port: port}
	if host == "localhost" || strings.HasPrefix(host, "127.") {
		return h
	}
	// An IP: is it a Service's ClusterIP?
	if isIPv4(host) {
		for _, ns := range []string{c.w.namespace, ""} {
			for _, s := range c.services(ctx, ns) {
				if s.Spec.ClusterIP == host {
					h.InCluster, h.Exists = true, true
					h.Service = s.Namespace + "/" + s.Name
					h.Ready, _ = c.endpoints(ctx, s.Namespace, s.Name)
					return h
				}
			}
		}
		return h
	}
	name, ns := host, c.w.namespace
	labelsOf := strings.Split(strings.TrimSuffix(host, "."), ".")
	switch {
	case len(labelsOf) == 1:
	case len(labelsOf) == 2:
		name, ns = labelsOf[0], labelsOf[1]
	case len(labelsOf) >= 3 && labelsOf[2] == "svc":
		name, ns = labelsOf[0], labelsOf[1]
	default:
		return h // an external name
	}
	if !isDNSLabel(name) || !isDNSLabel(ns) {
		return h
	}
	svcs := c.services(ctx, ns)
	if len(labelsOf) == 2 && svcs == nil {
		return h // "api.example": not a namespace we know
	}
	h.InCluster = true
	for i := range svcs {
		if svcs[i].Name == name {
			h.Exists = true
			h.Service = ns + "/" + name
			h.Ready, _ = c.endpoints(ctx, ns, name)
			if svcs[i].Spec.Type == corev1.ServiceTypeExternalName {
				h.Ready = 1 // resolved outside the cluster
			}
		}
	}
	if len(labelsOf) == 2 && !h.Exists {
		// "a.b" is only in-cluster if b is a namespace with Services.
		h.InCluster = len(svcs) > 0
	}
	return h
}

func isDNSLabel(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func isIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil || p == "" {
			return false
		}
	}
	return true
}

// controllerOf is the workload that owns a pod: the Deployment behind its
// ReplicaSet, or its StatefulSet, DaemonSet or Job. "" for a bare pod.
func controllerOf(ctx context.Context, cs kubernetes.Interface, p *corev1.Pod) (kind, name string) {
	if rs := ownerName(p.OwnerReferences, "ReplicaSet"); rs != "" {
		if r, err := cs.AppsV1().ReplicaSets(p.Namespace).Get(ctx, rs, metav1.GetOptions{}); err == nil {
			if dep := ownerName(r.OwnerReferences, "Deployment"); dep != "" {
				return "Deployment", dep
			}
		}
		return "", ""
	}
	for _, k := range []string{"StatefulSet", "DaemonSet", "Job"} {
		if n := ownerName(p.OwnerReferences, k); n != "" {
			return k, n
		}
	}
	return "", ""
}

// Owner maps a Pod target to the workload that owns it, so a report
// diagnoses the Deployment (with its rollout history) rather than one pod.
func Owner(ctx context.Context, cs kubernetes.Interface, t Target) Target {
	if t.Kind != "Pod" {
		return t
	}
	p, err := cs.CoreV1().Pods(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return t
	}
	if k, n := controllerOf(ctx, cs, p); k != "" {
		return Target{Kind: k, Namespace: t.Namespace, Name: n}
	}
	return t
}
