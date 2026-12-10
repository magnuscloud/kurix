package assess

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

// Source is a connected cluster. *inspect.Inspector implements it.
type Source interface {
	Clientset() kubernetes.Interface
	ContextName() string
}

// Run assesses the cluster behind src (read-only).
func Run(ctx context.Context, src Source, o Options) (*Report, error) {
	cs := src.Clientset()
	snap, err := collect(ctx, cs, o.Area)
	if err != nil {
		return nil, err
	}
	a := &run{
		ctx: ctx, cs: cs, s: snap, o: o,
		r: &Report{Context: src.ContextName(), GeneratedAt: time.Now().UTC(), Findings: []Finding{}, Unreadable: snap.unreadable},
	}
	a.index()
	if o.Area == "" || o.Area == Network {
		a.network()
	}
	if o.Area == "" || o.Area == Security {
		a.security()
		a.rbac()
	}
	if o.Area == "" || o.Area == Config {
		a.config()
	}
	a.r.Notes = append(a.r.Notes, a.notes...)
	if len(a.r.Unreadable) > 0 {
		a.r.Notes = append(a.r.Notes, "Kurix may not read "+strings.Join(a.r.Unreadable, ", ")+" with these credentials; checks that need them are marked skipped.")
	}
	a.r.finish(o.Area)
	return a.r, nil
}

// run holds one assessment's state.
type run struct {
	ctx   context.Context
	cs    kubernetes.Interface
	s     *snapshot
	o     Options
	r     *Report
	notes []string

	workloads []workload
	// owner maps namespace/pod to its top-level controller.
	owner map[string]Resource
	// backends is the state of each Service with a selector.
	backends map[string]*backend
	// warnings are Warning events by kind/namespace/name.
	warnings map[string][]string
}

// workload is a pod template and who owns it.
type workload struct {
	Resource
	spec   *corev1.PodSpec
	labels map[string]string
}

// backend is what a Service routes to.
type backend struct {
	svc       *corev1.Service
	pods      []*corev1.Pod
	ready     int
	sliceSeen bool // an EndpointSlice exists for the Service
	sliceUp   int  // ready endpoints in its slices
}

func (b *backend) hasReady() bool { return b.sliceUp > 0 || b.ready > 0 }

func key(ns, name string) string { return ns + "/" + name }

func (a *run) add(id string, sev Severity, res Resource, msg string, evidence []string, fix, cmd string) *Finding {
	c := checkByID(id)
	if sev == "" {
		sev = c.Severity
	}
	if evidence == nil {
		evidence = []string{}
	}
	a.r.Findings = append(a.r.Findings, Finding{Check: id, Area: c.Area, Severity: sev, Title: c.Title, Resource: res, Message: msg, Evidence: evidence, Fix: fix, Command: cmd})
	return &a.r.Findings[len(a.r.Findings)-1]
}

func (a *run) skipNS(ns string) bool { return !a.o.IncludeSystem && systemNamespace(ns) }

// index builds the lookups the checks share.
func (a *run) index() {
	s := a.s
	a.r.Scanned = Scanned{Pods: len(s.pods), Services: len(s.services), Ingresses: len(s.ingresses),
		NetworkPolicies: len(s.policies), RoleBindings: len(s.roleBindings) + len(s.clusterBindings), ResourceQuotas: len(s.quotas)}

	// Namespaces: from the list, or from the pods when it is unreadable.
	nsSet := map[string]bool{}
	for _, n := range s.namespaces {
		nsSet[n.Name] = true
	}
	for _, p := range s.pods {
		nsSet[p.Namespace] = true
	}
	a.r.Scanned.Namespaces = len(nsSet)
	skipped := []string{}
	for n := range nsSet {
		if a.skipNS(n) {
			skipped = append(skipped, n)
		}
	}
	sort.Strings(skipped)
	a.r.SkippedNamespaces = skipped

	// Pod owners: ReplicaSet → Deployment, Job → CronJob.
	rsOwner := map[string]string{}
	for _, rs := range s.replicaSets {
		if c := ownerOf(rs.OwnerReferences); c != nil && c.Kind == "Deployment" {
			rsOwner[key(rs.Namespace, rs.Name)] = c.Name
		}
	}
	jobOwner := map[string]string{}
	for _, j := range s.jobs {
		if c := ownerOf(j.OwnerReferences); c != nil && c.Kind == "CronJob" {
			jobOwner[key(j.Namespace, j.Name)] = c.Name
		}
	}
	a.owner = map[string]Resource{}
	for i := range s.pods {
		p := &s.pods[i]
		r := Resource{Kind: "Pod", Namespace: p.Namespace, Name: p.Name}
		if c := ownerOf(p.OwnerReferences); c != nil {
			r = Resource{Kind: c.Kind, Namespace: p.Namespace, Name: c.Name}
			switch c.Kind {
			case "ReplicaSet":
				if d, ok := rsOwner[key(p.Namespace, c.Name)]; ok {
					r = Resource{Kind: "Deployment", Namespace: p.Namespace, Name: d}
				}
			case "Job":
				if cj, ok := jobOwner[key(p.Namespace, c.Name)]; ok {
					r = Resource{Kind: "CronJob", Namespace: p.Namespace, Name: cj}
				}
			}
		}
		a.owner[key(p.Namespace, p.Name)] = r
	}

	// Workloads: the controllers' templates, and pods nobody owns.
	for i := range s.deployments {
		d := &s.deployments[i]
		a.workloads = append(a.workloads, workload{Resource{"Deployment", d.Namespace, d.Name}, &d.Spec.Template.Spec, d.Spec.Template.Labels})
	}
	for i := range s.statefulSets {
		d := &s.statefulSets[i]
		a.workloads = append(a.workloads, workload{Resource{"StatefulSet", d.Namespace, d.Name}, &d.Spec.Template.Spec, d.Spec.Template.Labels})
	}
	idleDS := 0
	for i := range s.daemonSets {
		d := &s.daemonSets[i]
		// A DaemonSet that schedules no pod (for example a Windows agent
		// on a Linux-only cluster) runs nothing to assess.
		if d.Status.DesiredNumberScheduled == 0 && d.Status.ObservedGeneration > 0 {
			idleDS++
			continue
		}
		a.workloads = append(a.workloads, workload{Resource{"DaemonSet", d.Namespace, d.Name}, &d.Spec.Template.Spec, d.Spec.Template.Labels})
	}
	for i := range s.cronJobs {
		d := &s.cronJobs[i]
		t := &d.Spec.JobTemplate.Spec.Template
		a.workloads = append(a.workloads, workload{Resource{"CronJob", d.Namespace, d.Name}, &t.Spec, t.Labels})
	}
	for i := range s.jobs {
		d := &s.jobs[i]
		if _, owned := jobOwner[key(d.Namespace, d.Name)]; owned || ownerOf(d.OwnerReferences) != nil {
			continue
		}
		a.workloads = append(a.workloads, workload{Resource{"Job", d.Namespace, d.Name}, &d.Spec.Template.Spec, d.Spec.Template.Labels})
	}
	if idleDS > 0 {
		a.notes = append(a.notes, fmt.Sprintf("%s that schedule no pods on this cluster's nodes were not assessed.", plural(idleDS, "DaemonSet", "DaemonSets")))
	}
	known := map[string]bool{}
	for _, w := range a.workloads {
		known[w.Kind+"/"+key(w.Namespace, w.Name)] = true
	}
	for i := range s.pods {
		p := &s.pods[i]
		o := a.owner[key(p.Namespace, p.Name)]
		if o.Kind == "Pod" || (!known[o.Kind+"/"+key(o.Namespace, o.Name)] && o.Kind != "Node") {
			if o.Kind != "Pod" {
				// Owned by something Kurix did not list (an operator's
				// custom resource): assess one pod per owner.
				k := o.Kind + "/" + key(o.Namespace, o.Name)
				if known[k] {
					continue
				}
				known[k] = true
			}
			a.workloads = append(a.workloads, workload{o, &p.Spec, p.Labels})
		}
	}
	sort.SliceStable(a.workloads, func(i, j int) bool { return a.workloads[i].Resource.String() < a.workloads[j].Resource.String() })
	n := 0
	for _, w := range a.workloads {
		if !a.skipNS(w.Namespace) {
			n++
		}
	}
	a.r.Scanned.Workloads = n

	// Service backends.
	a.backends = map[string]*backend{}
	podsByNS := map[string][]*corev1.Pod{}
	for i := range s.pods {
		p := &s.pods[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed || p.DeletionTimestamp != nil {
			continue
		}
		podsByNS[p.Namespace] = append(podsByNS[p.Namespace], p)
	}
	for i := range s.services {
		svc := &s.services[i]
		b := &backend{svc: svc}
		a.backends[key(svc.Namespace, svc.Name)] = b
		if len(svc.Spec.Selector) == 0 {
			continue
		}
		sel := labels.SelectorFromSet(svc.Spec.Selector)
		for _, p := range podsByNS[svc.Namespace] {
			if sel.Matches(labels.Set(p.Labels)) {
				b.pods = append(b.pods, p)
				if podReady(p) {
					b.ready++
				}
			}
		}
	}
	for _, sl := range s.slices {
		b := a.backends[key(sl.Namespace, sl.Labels["kubernetes.io/service-name"])]
		if b == nil {
			continue
		}
		b.sliceSeen = true
		for _, e := range sl.Endpoints {
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				b.sliceUp += len(e.Addresses)
			}
		}
	}

	a.warnings = map[string][]string{}
	sort.SliceStable(s.events, func(i, j int) bool { return eventTime(&s.events[i]).After(eventTime(&s.events[j])) })
	for _, e := range s.events {
		k := e.InvolvedObject.Kind + "/" + key(e.InvolvedObject.Namespace, e.InvolvedObject.Name)
		if len(a.warnings[k]) < 3 {
			a.warnings[k] = append(a.warnings[k], fmt.Sprintf("Event %s (×%d): %s", e.Reason, max(e.Count, 1), strings.TrimSpace(e.Message)))
		}
	}
}

func eventTime(e *corev1.Event) time.Time {
	if !e.LastTimestamp.IsZero() {
		return e.LastTimestamp.Time
	}
	if !e.EventTime.IsZero() {
		return e.EventTime.Time
	}
	return e.CreationTimestamp.Time
}

func ownerOf(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		if refs[i].Controller != nil && *refs[i].Controller {
			return &refs[i]
		}
	}
	if len(refs) > 0 {
		return &refs[0]
	}
	return nil
}

// podReady reports whether a running pod is ready to serve.
func podReady(p *corev1.Pod) bool {
	if p.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	if len(p.Status.ContainerStatuses) == 0 {
		return false
	}
	for _, c := range p.Status.ContainerStatuses {
		if !c.Ready {
			return false
		}
	}
	return true
}

// podWhy is the most telling reason a pod is not ready.
func podWhy(p *corev1.Pod) string {
	for _, c := range p.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil && w.Reason != "" {
			return w.Reason
		}
		if t := c.State.Terminated; t != nil && t.Reason != "" {
			return t.Reason
		}
		if !c.Ready {
			return "container " + c.Name + " not ready"
		}
	}
	for _, c := range p.Status.Conditions {
		if c.Status != corev1.ConditionTrue && c.Reason != "" {
			return c.Reason
		}
	}
	return string(p.Status.Phase)
}

func selectorString(m map[string]string) string {
	return labels.SelectorFromSet(m).String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func limit(l []string, n int) []string {
	if len(l) <= n {
		return l
	}
	return append(l[:n:n], fmt.Sprintf("… and %d more", len(l)-n))
}
