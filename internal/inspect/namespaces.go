package inspect

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// NamespaceInfo is one row of the Namespaces view.
type NamespaceInfo struct {
	Name      string    `json:"name"`
	Phase     string    `json:"phase"` // Active or Terminating
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	Pods      int       `json:"pods"`
	// RunningPods are Running pods; UnhealthyPods are not Healthy.
	RunningPods        int `json:"runningPods"`
	UnhealthyPods      int `json:"unhealthyPods"`
	Workloads          int `json:"workloads"`
	UnhealthyWorkloads int `json:"unhealthyWorkloads"`
	Services           int `json:"services"`
	WarningEvents      int `json:"warningEvents"`
	// Findings counts the health findings in this namespace.
	Findings int `json:"findings"`
}

// WorkloadInfo is a Deployment, StatefulSet, DaemonSet, CronJob or Job.
type WorkloadInfo struct {
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Status    Status    `json:"status"`
	Ready     string    `json:"ready"` // "2/3", or the schedule for a CronJob
	Images    []string  `json:"images"`
	Message   string    `json:"message,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// ServiceInfo is a Service and how many endpoints back it.
type ServiceInfo struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	ClusterIP string   `json:"clusterIP"`
	Ports     []string `json:"ports"`
	Selector  string   `json:"selector,omitempty"`
	// Endpoints is -1 when EndpointSlices could not be read.
	ReadyEndpoints    int       `json:"readyEndpoints"`
	NotReadyEndpoints int       `json:"notReadyEndpoints"`
	CreatedAt         time.Time `json:"createdAt"`
}

// QuotaUsage is one resource line of a ResourceQuota.
type QuotaUsage struct {
	Resource string `json:"resource"`
	Used     string `json:"used"`
	Hard     string `json:"hard"`
	// Percent is used/hard, or -1 when it cannot be computed.
	Percent int `json:"percent"`
}

// QuotaInfo is a ResourceQuota.
type QuotaInfo struct {
	Name   string       `json:"name"`
	Status Status       `json:"status"` // Warning at 90% or more, Critical at 100%
	Usage  []QuotaUsage `json:"usage"`
}

// LimitInfo is one entry of a LimitRange.
type LimitInfo struct {
	Type           string `json:"type"`
	Default        string `json:"default,omitempty"`
	DefaultRequest string `json:"defaultRequest,omitempty"`
	Min            string `json:"min,omitempty"`
	Max            string `json:"max,omitempty"`
}

// LimitRangeInfo is a LimitRange.
type LimitRangeInfo struct {
	Name   string      `json:"name"`
	Limits []LimitInfo `json:"limits"`
}

// NamespaceDetail is everything Kurix knows about one namespace.
type NamespaceDetail struct {
	NamespaceInfo
	Labels       map[string]string `json:"labels,omitempty"`
	WorkloadList []WorkloadInfo    `json:"workloadList"`
	PodList      []PodInfo         `json:"podList"`
	ServiceList  []ServiceInfo     `json:"serviceList"`
	Events       []EventInfo       `json:"events"`
	Quotas       []QuotaInfo       `json:"quotas"`
	LimitRanges  []LimitRangeInfo  `json:"limitRanges"`
	FindingList  []Finding         `json:"findingList"`
	// Unreadable lists what Kurix had no permission to read.
	Unreadable []string `json:"unreadable,omitempty"`
}

// ErrNamespaceNotFound is returned by Namespace for an unknown name.
var ErrNamespaceNotFound = fmt.Errorf("namespace not found")

type nsCounts struct{ services, workloads, unhealthyWorkloads int }

// Namespaces lists every namespace with its pod, workload and finding
// counts (read-only).
func (in *Inspector) Namespaces(ctx context.Context) ([]NamespaceInfo, error) {
	h, err := in.Health(ctx)
	if err != nil {
		return nil, err
	}
	byName := map[string]*NamespaceInfo{}
	get := func(name string) *NamespaceInfo {
		if n, ok := byName[name]; ok {
			return n
		}
		n := &NamespaceInfo{Name: name, Phase: string(corev1.NamespaceActive), Status: StatusHealthy}
		byName[name] = n
		return n
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		nsList []corev1.Namespace
		nsErr  error
		extra  = map[string]*nsCounts{}
		cnt    = func(ns string) *nsCounts {
			c := extra[ns]
			if c == nil {
				c = &nsCounts{}
				extra[ns] = c
			}
			return c
		}
	)
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	run(func() {
		l, err := in.cs.CoreV1().Namespaces().List(ctx, cheapList)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			nsErr = err
			return
		}
		nsList = l.Items
	})
	run(func() {
		if l, err := in.cs.CoreV1().Services("").List(ctx, cheapList); err == nil {
			mu.Lock()
			for i := range l.Items {
				cnt(l.Items[i].Namespace).services++
			}
			mu.Unlock()
		}
	})
	run(func() {
		if l, err := in.cs.AppsV1().StatefulSets("").List(ctx, cheapList); err == nil {
			mu.Lock()
			for i := range l.Items {
				c := cnt(l.Items[i].Namespace)
				c.workloads++
				if statefulSetWorkload(&l.Items[i]).Status != StatusHealthy {
					c.unhealthyWorkloads++
				}
			}
			mu.Unlock()
		}
	})
	run(func() {
		if l, err := in.cs.AppsV1().DaemonSets("").List(ctx, cheapList); err == nil {
			mu.Lock()
			for i := range l.Items {
				c := cnt(l.Items[i].Namespace)
				c.workloads++
				if daemonSetWorkload(&l.Items[i]).Status != StatusHealthy {
					c.unhealthyWorkloads++
				}
			}
			mu.Unlock()
		}
	})
	run(func() {
		if l, err := in.cs.BatchV1().CronJobs("").List(ctx, cheapList); err == nil {
			mu.Lock()
			for i := range l.Items {
				cnt(l.Items[i].Namespace).workloads++
			}
			mu.Unlock()
		}
	})
	var deps []DeploymentInfo
	run(func() {
		d, err := in.Deployments(ctx, "")
		if err == nil {
			mu.Lock()
			deps = d
			mu.Unlock()
		}
	})
	var pods []corev1.Pod
	run(func() {
		p, err := in.listPods(ctx, "")
		if err == nil {
			mu.Lock()
			pods = p
			mu.Unlock()
		}
	})
	var evs []corev1.Event
	run(func() {
		e, err := in.listEvents(ctx, "", true)
		if err == nil {
			mu.Lock()
			evs = e
			mu.Unlock()
		}
	})
	wg.Wait()
	if nsErr != nil && !apierrors.IsForbidden(nsErr) {
		return nil, fmt.Errorf("listing namespaces: %w", nsErr)
	}

	for i := range nsList {
		n := get(nsList[i].Name)
		n.Phase = string(nsList[i].Status.Phase)
		if n.Phase == "" {
			n.Phase = string(corev1.NamespaceActive)
		}
		n.CreatedAt = nsList[i].CreationTimestamp.Time
		if nsList[i].Status.Phase == corev1.NamespaceTerminating {
			n.Status = StatusWarning
		}
	}
	for _, hn := range h.Namespaces { // also covers namespaces RBAC hides from the list
		n := get(hn.Name)
		n.Status = worse(n.Status, hn.Status)
	}
	for i := range pods {
		p := podInfo(&pods[i])
		n := get(p.Namespace)
		n.Pods++
		if p.Phase == string(corev1.PodRunning) {
			n.RunningPods++
		}
		if p.Status != StatusHealthy {
			n.UnhealthyPods++
		}
	}
	for _, d := range deps {
		n := get(d.Namespace)
		n.Workloads++
		if d.Status != StatusHealthy {
			n.UnhealthyWorkloads++
		}
	}
	for ns, c := range extra {
		if _, known := byName[ns]; !known && c.workloads+c.services == 0 {
			continue
		}
		n := get(ns)
		n.Services += c.services
		n.Workloads += c.workloads
		n.UnhealthyWorkloads += c.unhealthyWorkloads
		if c.unhealthyWorkloads > 0 {
			n.Status = worse(n.Status, StatusWarning)
		}
	}
	for i := range evs {
		if evs[i].Type == corev1.EventTypeWarning && evs[i].Namespace != "" {
			get(evs[i].Namespace).WarningEvents++
		}
	}
	for _, f := range h.Findings {
		if ns, _, ok := strings.Cut(f.Name, "/"); ok {
			if n, known := byName[ns]; known && f.Kind != "Node" {
				n.Findings++
			}
		}
	}
	out := make([]NamespaceInfo, 0, len(byName))
	for _, n := range byName {
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Namespace returns the detail view of one namespace (read-only).
func (in *Inspector) Namespace(ctx context.Context, name string) (*NamespaceDetail, error) {
	// Only this namespace is read: summarising every namespace of the cluster
	// first (every service, pod and workload) made this view take a minute
	// over a tunnel.
	// Never wait long: whatever has not arrived in a few seconds is reported
	// as unreadable and the rest is shown.
	ctx, cancelAll := context.WithTimeout(ctx, nsReadTimeout)
	defer cancelAll()
	d := &NamespaceDetail{NamespaceInfo: NamespaceInfo{Name: name, Phase: string(corev1.NamespaceActive), Status: StatusHealthy}}
	nsMissing := false
	d.WorkloadList, d.PodList, d.ServiceList = []WorkloadInfo{}, []PodInfo{}, []ServiceInfo{}
	d.Events, d.Quotas, d.LimitRanges, d.FindingList = []EventInfo{}, []QuotaInfo{}, []LimitRangeInfo{}, []Finding{}

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	// read runs one list; a permission error is noted and skipped.
	read := func(what string, f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := f()
			if err == nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
				d.Unreadable = append(d.Unreadable, what)
			} else {
				d.Unreadable = append(d.Unreadable, what+" ("+err.Error()+")")
			}
		}()
	}
	add := func(w ...WorkloadInfo) { mu.Lock(); d.WorkloadList = append(d.WorkloadList, w...); mu.Unlock() }
	cs := in.cs

	read("namespace", func() error {
		ns, err := cs.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			mu.Lock()
			d.Labels = ns.Labels
			d.CreatedAt = ns.CreationTimestamp.Time
			if ns.Status.Phase != "" {
				d.Phase = string(ns.Status.Phase)
			}
			if ns.Status.Phase == corev1.NamespaceTerminating {
				d.Status = worse(d.Status, StatusWarning)
			}
			mu.Unlock()
		} else if apierrors.IsNotFound(err) {
			mu.Lock()
			nsMissing = true
			mu.Unlock()
			return nil
		}
		return err
	})
	read("deployments", func() error {
		l, err := in.nsDeployments(ctx, name)
		for i := range l {
			di := deploymentInfo(&l[i])
			add(WorkloadInfo{Kind: "Deployment", Name: di.Name, Status: di.Status,
				Ready: fmt.Sprintf("%d/%d", di.Available, di.Desired), Images: di.Images, Message: di.Message, CreatedAt: di.CreatedAt})
		}
		return err
	})
	read("statefulsets", func() error {
		l, err := cs.AppsV1().StatefulSets(name).List(ctx, cheapList)
		if err == nil {
			for i := range l.Items {
				add(statefulSetWorkload(&l.Items[i]))
			}
		}
		return err
	})
	read("daemonsets", func() error {
		l, err := cs.AppsV1().DaemonSets(name).List(ctx, cheapList)
		if err == nil {
			for i := range l.Items {
				add(daemonSetWorkload(&l.Items[i]))
			}
		}
		return err
	})
	read("cronjobs", func() error {
		l, err := cs.BatchV1().CronJobs(name).List(ctx, cheapList)
		if err == nil {
			for i := range l.Items {
				c := &l.Items[i]
				w := WorkloadInfo{Kind: "CronJob", Name: c.Name, Status: StatusHealthy, Ready: c.Spec.Schedule,
					Images: podImages(&c.Spec.JobTemplate.Spec.Template.Spec), CreatedAt: c.CreationTimestamp.Time}
				if c.Spec.Suspend != nil && *c.Spec.Suspend {
					w.Message = "suspended"
				}
				add(w)
			}
		}
		return err
	})
	read("jobs", func() error {
		l, err := cs.BatchV1().Jobs(name).List(ctx, cheapList)
		if err == nil {
			for i := range l.Items {
				add(jobWorkload(&l.Items[i]))
			}
		}
		return err
	})
	read("pods", func() error {
		l, err := in.nsPods(ctx, name)
		mu.Lock()
		defer mu.Unlock()
		for i := range l {
			d.PodList = append(d.PodList, podInfo(&l[i]))
		}
		return err
	})
	read("events", func() error {
		l, err := in.listEvents(ctx, name, false)
		mu.Lock()
		defer mu.Unlock()
		for i := range l {
			d.Events = append(d.Events, eventInfo(&l[i]))
		}
		return err
	})
	read("services", func() error {
		l, err := cs.CoreV1().Services(name).List(ctx, cheapList)
		if err != nil {
			return err
		}
		ready, notReady := map[string]int{}, map[string]int{}
		if es, eerr := cs.DiscoveryV1().EndpointSlices(name).List(ctx, cheapList); eerr == nil {
			for i := range es.Items {
				svc := es.Items[i].Labels[discoveryv1.LabelServiceName]
				for _, e := range es.Items[i].Endpoints {
					if e.Conditions.Ready == nil || *e.Conditions.Ready {
						ready[svc]++
					} else {
						notReady[svc]++
					}
				}
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for i := range l.Items {
			s := &l.Items[i]
			si := ServiceInfo{Name: s.Name, Type: string(s.Spec.Type), ClusterIP: s.Spec.ClusterIP, Ports: []string{},
				ReadyEndpoints: ready[s.Name], NotReadyEndpoints: notReady[s.Name], CreatedAt: s.CreationTimestamp.Time}
			for _, p := range s.Spec.Ports {
				si.Ports = append(si.Ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
			}
			si.Selector = selectorString(s.Spec.Selector)
			d.ServiceList = append(d.ServiceList, si)
		}
		return nil
	})
	read("resource quotas", func() error {
		l, err := cs.CoreV1().ResourceQuotas(name).List(ctx, cheapList)
		if err == nil {
			mu.Lock()
			for i := range l.Items {
				d.Quotas = append(d.Quotas, quotaInfo(&l.Items[i]))
			}
			mu.Unlock()
		}
		return err
	})
	read("limit ranges", func() error {
		l, err := cs.CoreV1().LimitRanges(name).List(ctx, cheapList)
		if err == nil {
			mu.Lock()
			for i := range l.Items {
				d.LimitRanges = append(d.LimitRanges, limitRangeInfo(&l.Items[i]))
			}
			mu.Unlock()
		}
		return err
	})
	wg.Wait()

	// Findings come from this namespace's own pods and workloads, never from
	// a cluster-wide health run (which lists every pod of the cluster).
	d.FindingList = nsFindings(d)
	for _, f := range d.FindingList {
		d.Status = worse(d.Status, f.Severity)
	}
	if nsMissing && len(d.PodList) == 0 && len(d.WorkloadList) == 0 {
		return nil, ErrNamespaceNotFound
	}
	// The summary numbers come from what was just read.
	d.Findings = len(d.FindingList)
	d.Services = len(d.ServiceList)
	d.Pods = len(d.PodList)
	for _, p := range d.PodList {
		if p.Phase == string(corev1.PodRunning) {
			d.RunningPods++
		}
		if p.Status != StatusHealthy {
			d.UnhealthyPods++
		}
	}
	d.Workloads = len(d.WorkloadList)
	for _, w := range d.WorkloadList {
		if w.Status != StatusHealthy {
			d.UnhealthyWorkloads++
		}
	}
	for _, e := range d.Events {
		if e.Type == corev1.EventTypeWarning {
			d.WarningEvents++
		}
	}
	sort.Strings(d.Unreadable)
	sort.Slice(d.WorkloadList, func(i, j int) bool {
		a, b := d.WorkloadList[i], d.WorkloadList[j]
		if severityRank(a.Status) != severityRank(b.Status) {
			return severityRank(a.Status) > severityRank(b.Status)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	sort.Slice(d.PodList, func(i, j int) bool {
		a, b := d.PodList[i], d.PodList[j]
		if severityRank(a.Status) != severityRank(b.Status) {
			return severityRank(a.Status) > severityRank(b.Status)
		}
		return a.Name < b.Name
	})
	sort.Slice(d.ServiceList, func(i, j int) bool { return d.ServiceList[i].Name < d.ServiceList[j].Name })
	sort.Slice(d.Quotas, func(i, j int) bool { return d.Quotas[i].Name < d.Quotas[j].Name })
	sort.Slice(d.LimitRanges, func(i, j int) bool { return d.LimitRanges[i].Name < d.LimitRanges[j].Name })
	sort.Slice(d.Events, func(i, j int) bool {
		a, b := d.Events[i], d.Events[j]
		if (a.Type == corev1.EventTypeWarning) != (b.Type == corev1.EventTypeWarning) {
			return a.Type == corev1.EventTypeWarning
		}
		return a.LastSeen.After(b.LastSeen)
	})
	if len(d.Events) > 200 {
		d.Events = d.Events[:200]
	}
	return d, nil
}

func podImages(s *corev1.PodSpec) []string {
	out := []string{}
	for _, c := range s.Containers {
		out = append(out, c.Image)
	}
	return out
}

func selectorString(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ",")
}

func statefulSetWorkload(s *appsv1.StatefulSet) WorkloadInfo {
	desired := int32(1)
	if s.Spec.Replicas != nil {
		desired = *s.Spec.Replicas
	}
	return WorkloadInfo{Kind: "StatefulSet", Name: s.Name, Status: replicaStatus(desired, s.Status.ReadyReplicas),
		Ready: fmt.Sprintf("%d/%d", s.Status.ReadyReplicas, desired), Images: podImages(&s.Spec.Template.Spec), CreatedAt: s.CreationTimestamp.Time}
}

func daemonSetWorkload(s *appsv1.DaemonSet) WorkloadInfo {
	desired := s.Status.DesiredNumberScheduled
	return WorkloadInfo{Kind: "DaemonSet", Name: s.Name, Status: replicaStatus(desired, s.Status.NumberReady),
		Ready: fmt.Sprintf("%d/%d", s.Status.NumberReady, desired), Images: podImages(&s.Spec.Template.Spec), CreatedAt: s.CreationTimestamp.Time}
}

func replicaStatus(desired, ready int32) Status {
	switch {
	case desired == 0 || ready >= desired:
		return StatusHealthy
	case ready == 0:
		return StatusCritical
	default:
		return StatusWarning
	}
}

func jobWorkload(j *batchv1.Job) WorkloadInfo {
	w := WorkloadInfo{Kind: "Job", Name: j.Name, Status: StatusHealthy, Images: podImages(&j.Spec.Template.Spec),
		Ready: fmt.Sprintf("%d succeeded", j.Status.Succeeded), CreatedAt: j.CreationTimestamp.Time}
	for _, c := range j.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue {
			w.Status, w.Message = StatusCritical, firstNonEmpty(c.Message, c.Reason)
		}
	}
	return w
}

func quotaInfo(q *corev1.ResourceQuota) QuotaInfo {
	qi := QuotaInfo{Name: q.Name, Status: StatusHealthy, Usage: []QuotaUsage{}}
	names := make([]string, 0, len(q.Status.Hard))
	for k := range q.Status.Hard {
		names = append(names, string(k))
	}
	sort.Strings(names)
	for _, n := range names {
		hard := q.Status.Hard[corev1.ResourceName(n)]
		used := q.Status.Used[corev1.ResourceName(n)]
		u := QuotaUsage{Resource: n, Used: used.String(), Hard: hard.String(), Percent: -1}
		if hard.MilliValue() > 0 {
			u.Percent = int(used.MilliValue() * 100 / hard.MilliValue())
		}
		switch {
		case u.Percent >= 100:
			qi.Status = worse(qi.Status, StatusCritical)
		case u.Percent >= 90:
			qi.Status = worse(qi.Status, StatusWarning)
		}
		qi.Usage = append(qi.Usage, u)
	}
	return qi
}

func limitRangeInfo(l *corev1.LimitRange) LimitRangeInfo {
	li := LimitRangeInfo{Name: l.Name, Limits: []LimitInfo{}}
	for _, it := range l.Spec.Limits {
		li.Limits = append(li.Limits, LimitInfo{Type: string(it.Type), Default: resourceList(it.Default),
			DefaultRequest: resourceList(it.DefaultRequest), Min: resourceList(it.Min), Max: resourceList(it.Max)})
	}
	return li
}

func resourceList(r corev1.ResourceList) string {
	keys := make([]string, 0, len(r))
	for k := range r {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		q := r[corev1.ResourceName(k)]
		parts = append(parts, k+"="+q.String())
	}
	return strings.Join(parts, ", ")
}

// cheapList is answered from the API server's own cache: nothing here needs a
// consistent read from etcd, and over a tunnel the difference is seconds.
var cheapList = metav1.ListOptions{ResourceVersion: "0"}

// nsReadTimeout bounds how long a namespace view waits for the cluster.
const nsReadTimeout = 8 * time.Second

// nsPods lists one namespace's pods without ever waiting for, or starting,
// a cluster-wide list: from the informer if it is ready, otherwise a
// namespace-scoped list answered from the API server's cache.
func (in *Inspector) nsPods(ctx context.Context, ns string) ([]corev1.Pod, error) {
	if in.cache != nil && in.cache.synced["pods"]() {
		l, err := in.cache.pods.Pods(ns).List(labels.Everything())
		return derefAll(l), err
	}
	r, err := in.cs.CoreV1().Pods(ns).List(ctx, cheapList)
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

// nsDeployments is nsPods for Deployments.
func (in *Inspector) nsDeployments(ctx context.Context, ns string) ([]appsv1.Deployment, error) {
	if in.cache != nil && in.cache.synced["deployments"]() {
		l, err := in.cache.deps.Deployments(ns).List(labels.Everything())
		return derefAll(l), err
	}
	r, err := in.cs.AppsV1().Deployments(ns).List(ctx, cheapList)
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

// nsFindings explains what is unhealthy in the namespace from the pods,
// workloads and Warning events already read for it.
func nsFindings(d *NamespaceDetail) []Finding {
	out := []Finding{}
	warn := map[string][]string{} // Kind/name -> events, newest first
	events := append([]EventInfo{}, d.Events...)
	sort.Slice(events, func(i, j int) bool { return events[i].LastSeen.After(events[j].LastSeen) })
	for _, e := range events {
		if e.Type == corev1.EventTypeWarning && len(warn[e.Object]) < 3 {
			warn[e.Object] = append(warn[e.Object], fmt.Sprintf("%s (×%d): %s", e.Reason, e.Count, e.Message))
		}
	}
	for _, p := range d.PodList {
		if p.Status == StatusHealthy {
			continue
		}
		msg := firstNonEmpty(p.Message, p.Reason, p.Phase)
		out = append(out, Finding{Severity: p.Status, Kind: "Pod", Name: d.Name + "/" + p.Name, Reason: p.Reason, Message: msg, Evidence: warn["Pod/"+p.Name]})
	}
	for _, w := range d.WorkloadList {
		if w.Status == StatusHealthy || w.Kind == "Job" && w.Status != StatusCritical {
			continue
		}
		msg := fmt.Sprintf("%s %s ready", w.Ready, w.Kind)
		if w.Message != "" {
			msg += ": " + w.Message
		}
		out = append(out, Finding{Severity: w.Status, Kind: w.Kind, Name: d.Name + "/" + w.Name, Reason: "Unavailable", Message: msg, Evidence: warn[w.Kind+"/"+w.Name]})
	}
	sort.SliceStable(out, func(i, j int) bool { return severityRank(out[i].Severity) > severityRank(out[j].Severity) })
	return out
}
