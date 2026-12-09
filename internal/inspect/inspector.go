package inspect

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Inspector reads cluster state through a Kubernetes clientset.
// It is safe for concurrent use.
type Inspector struct {
	cs      kubernetes.Interface
	context string
	server  string
	now     func() time.Time
}

// New returns an Inspector. contextName and server are informational only.
func New(cs kubernetes.Interface, contextName, server string) *Inspector {
	return &Inspector{cs: cs, context: contextName, server: server, now: time.Now}
}

// Nodes lists all nodes with their health classification.
func (in *Inspector) Nodes(ctx context.Context) ([]NodeInfo, error) {
	nodes, err := in.cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	pods, err := in.cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	perNode := map[string]int{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName != "" && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
			perNode[p.Spec.NodeName]++
		}
	}
	out := make([]NodeInfo, 0, len(nodes.Items))
	for i := range nodes.Items {
		ni := nodeInfo(&nodes.Items[i])
		ni.PodCount = perNode[ni.Name]
		out = append(out, ni)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Pods lists pods in a namespace ("" for all namespaces).
func (in *Inspector) Pods(ctx context.Context, namespace string) ([]PodInfo, error) {
	pods, err := in.cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	out := make([]PodInfo, 0, len(pods.Items))
	for i := range pods.Items {
		out = append(out, podInfo(&pods.Items[i]))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Deployments lists deployments in a namespace ("" for all namespaces).
func (in *Inspector) Deployments(ctx context.Context, namespace string) ([]DeploymentInfo, error) {
	deps, err := in.cs.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing deployments: %w", err)
	}
	out := make([]DeploymentInfo, 0, len(deps.Items))
	for i := range deps.Items {
		out = append(out, deploymentInfo(&deps.Items[i]))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// EventFilter narrows the events returned by Events.
type EventFilter struct {
	Namespace   string
	WarningOnly bool
	Limit       int // 0 means no limit
}

// Events lists events, newest first.
func (in *Inspector) Events(ctx context.Context, f EventFilter) ([]EventInfo, error) {
	opts := metav1.ListOptions{}
	if f.WarningOnly {
		opts.FieldSelector = "type=" + corev1.EventTypeWarning
	}
	evs, err := in.cs.CoreV1().Events(f.Namespace).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("listing events: %w", err)
	}
	out := make([]EventInfo, 0, len(evs.Items))
	for i := range evs.Items {
		e := &evs.Items[i]
		// Field selectors are not honoured by every fake/proxy; filter again.
		if f.WarningOnly && e.Type != corev1.EventTypeWarning {
			continue
		}
		out = append(out, eventInfo(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// Health builds the cluster-wide health summary.
func (in *Inspector) Health(ctx context.Context) (*ClusterHealth, error) {
	h := &ClusterHealth{
		Context:     in.context,
		Server:      in.server,
		Status:      StatusHealthy,
		GeneratedAt: in.now().UTC(),
		Findings:    []Finding{},
	}
	if v, err := in.cs.Discovery().ServerVersion(); err == nil {
		h.Version = v.GitVersion
	}

	nodes, err := in.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	pods, err := in.Pods(ctx, "")
	if err != nil {
		return nil, err
	}
	deps, err := in.Deployments(ctx, "")
	if err != nil {
		return nil, err
	}
	warnings, err := in.Events(ctx, EventFilter{WarningOnly: true})
	if err != nil {
		return nil, err
	}
	h.WarningEvents = len(warnings)

	// Nodes.
	h.Nodes.Total = len(nodes)
	for _, n := range nodes {
		if n.Ready {
			h.Nodes.Ready++
		} else {
			h.Nodes.NotReady++
			h.add(Finding{StatusCritical, "Node", n.Name, "Node is NotReady"})
		}
		if len(n.Conditions) > 0 {
			h.Nodes.Pressure++
			h.add(Finding{StatusWarning, "Node", n.Name, "Node reports " + strings.Join(n.Conditions, ", ")})
		}
		if n.Unschedulable {
			h.Nodes.Cordoned++
		}
	}
	if h.Nodes.Total == 0 {
		h.add(Finding{StatusCritical, "Cluster", "", "No nodes registered"})
	}

	// Namespaces are rolled up from pods and deployments.
	ns := map[string]*NamespaceHealth{}
	nsFor := func(name string) *NamespaceHealth {
		if n, ok := ns[name]; ok {
			return n
		}
		n := &NamespaceHealth{Name: name, Status: StatusHealthy}
		ns[name] = n
		return n
	}

	// Pods.
	h.Pods.Total = len(pods)
	for _, p := range pods {
		n := nsFor(p.Namespace)
		n.Pods++
		h.Pods.Restarts += p.Restarts
		switch corev1.PodPhase(p.Phase) {
		case corev1.PodRunning:
			h.Pods.Running++
		case corev1.PodPending:
			h.Pods.Pending++
		case corev1.PodSucceeded:
			h.Pods.Succeeded++
		case corev1.PodFailed:
			h.Pods.Failed++
		}
		if p.Status == StatusCritical || p.Status == StatusWarning {
			h.Pods.Unhealthy++
			n.UnhealthyPods++
			n.Status = worse(n.Status, p.Status)
			msg := p.Phase
			if p.Reason != "" {
				msg = p.Reason
			}
			if p.Restarts > 0 {
				msg = fmt.Sprintf("%s (%d restarts)", msg, p.Restarts)
			}
			h.add(Finding{p.Status, "Pod", p.Namespace + "/" + p.Name, msg})
		}
	}

	// Deployments.
	h.Deployments.Total = len(deps)
	for _, d := range deps {
		n := nsFor(d.Namespace)
		n.Deployments++
		switch d.Status {
		case StatusHealthy:
			h.Deployments.Available++
		case StatusWarning:
			h.Deployments.Degraded++
			n.Status = worse(n.Status, StatusWarning)
			h.add(Finding{StatusWarning, "Deployment", d.Namespace + "/" + d.Name,
				fmt.Sprintf("%d/%d replicas available", d.Available, d.Desired)})
		case StatusCritical:
			h.Deployments.Unavailable++
			n.UnavailableDeploys++
			n.Status = worse(n.Status, StatusCritical)
			h.add(Finding{StatusCritical, "Deployment", d.Namespace + "/" + d.Name,
				fmt.Sprintf("0/%d replicas available", d.Desired)})
		}
	}

	h.Namespaces = make([]NamespaceHealth, 0, len(ns))
	for _, n := range ns {
		h.Namespaces = append(h.Namespaces, *n)
	}
	sort.Slice(h.Namespaces, func(i, j int) bool { return h.Namespaces[i].Name < h.Namespaces[j].Name })
	sort.SliceStable(h.Findings, func(i, j int) bool {
		return severityRank(h.Findings[i].Severity) > severityRank(h.Findings[j].Severity)
	})
	return h, nil
}

func (h *ClusterHealth) add(f Finding) {
	h.Findings = append(h.Findings, f)
	h.Status = worse(h.Status, f.Severity)
}

func severityRank(s Status) int {
	switch s {
	case StatusCritical:
		return 3
	case StatusWarning:
		return 2
	case StatusUnknown:
		return 1
	}
	return 0
}

// ---- converters -----------------------------------------------------------

var pressureConditions = []corev1.NodeConditionType{
	corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure, corev1.NodeNetworkUnavailable,
}

func nodeInfo(n *corev1.Node) NodeInfo {
	ni := NodeInfo{
		Name:           n.Name,
		Status:         StatusUnknown,
		Unschedulable:  n.Spec.Unschedulable,
		Conditions:     []string{},
		KubeletVersion: n.Status.NodeInfo.KubeletVersion,
		OSImage:        n.Status.NodeInfo.OSImage,
		CPUCapacity:    n.Status.Capacity.Cpu().String(),
		MemoryCapacity: n.Status.Capacity.Memory().String(),
		CPUAllocatable: n.Status.Allocatable.Cpu().String(),
		MemAllocatable: n.Status.Allocatable.Memory().String(),
		Labels:         n.Labels,
		CreatedAt:      n.CreationTimestamp.Time,
		Roles:          nodeRoles(n.Labels),
	}
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			ni.InternalIP = a.Address
		}
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			ni.Ready = c.Status == corev1.ConditionTrue
			if ni.Ready {
				ni.Status = StatusHealthy
			} else {
				ni.Status = StatusCritical
			}
		}
		for _, pc := range pressureConditions {
			if c.Type == pc && c.Status == corev1.ConditionTrue {
				ni.Conditions = append(ni.Conditions, string(c.Type))
			}
		}
	}
	if ni.Status == StatusHealthy && (len(ni.Conditions) > 0 || ni.Unschedulable) {
		ni.Status = StatusWarning
	}
	return ni
}

func nodeRoles(labels map[string]string) []string {
	roles := []string{}
	const prefix = "node-role.kubernetes.io/"
	for k := range labels {
		if strings.HasPrefix(k, prefix) {
			if r := strings.TrimPrefix(k, prefix); r != "" {
				roles = append(roles, r)
			}
		}
	}
	sort.Strings(roles)
	if len(roles) == 0 {
		roles = append(roles, "worker")
	}
	return roles
}

// criticalReasons are container waiting/terminated reasons that indicate a
// workload is broken rather than merely starting up.
var criticalReasons = map[string]bool{
	"CrashLoopBackOff":           true,
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"InvalidImageName":           true,
	"CreateContainerConfigError": true,
	"CreateContainerError":       true,
	"RunContainerError":          true,
	"OOMKilled":                  true,
	"Error":                      true,
}

// restartWarningThreshold flags pods that restart often even if currently Running.
const restartWarningThreshold = 5

func podInfo(p *corev1.Pod) PodInfo {
	pi := PodInfo{
		Namespace:  p.Namespace,
		Name:       p.Name,
		Phase:      string(p.Status.Phase),
		Reason:     p.Status.Reason,
		Node:       p.Spec.NodeName,
		PodIP:      p.Status.PodIP,
		CreatedAt:  p.CreationTimestamp.Time,
		Containers: []ContainerInfo{},
	}
	if len(p.OwnerReferences) > 0 {
		pi.Owner = p.OwnerReferences[0].Kind + "/" + p.OwnerReferences[0].Name
	}

	ready := 0
	reason := ""
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		ci := ContainerInfo{Name: cs.Name, Image: cs.Image, Ready: cs.Ready, RestartCount: int(cs.RestartCount)}
		switch {
		case cs.State.Waiting != nil:
			ci.State, ci.Reason = "Waiting", cs.State.Waiting.Reason
		case cs.State.Terminated != nil:
			ci.State, ci.Reason = "Terminated", cs.State.Terminated.Reason
		case cs.State.Running != nil:
			ci.State = "Running"
		}
		if cs.LastTerminationState.Terminated != nil {
			ci.LastReason = cs.LastTerminationState.Terminated.Reason
		}
		pi.Restarts += ci.RestartCount
		pi.Containers = append(pi.Containers, ci)
		if ci.Reason != "" && ci.Reason != "Completed" && reason == "" {
			reason = ci.Reason
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Ready {
			ready++
		}
	}
	pi.Ready = fmt.Sprintf("%d/%d", ready, len(p.Spec.Containers))
	if reason != "" {
		pi.Reason = reason
	}
	if pi.Reason == "" && p.Status.Phase == corev1.PodPending {
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				pi.Reason = c.Reason // typically "Unschedulable"
			}
		}
	}
	if p.DeletionTimestamp != nil {
		pi.Reason = "Terminating"
	}
	pi.Status = classifyPod(p, pi, ready)
	return pi
}

func classifyPod(p *corev1.Pod, pi PodInfo, ready int) Status {
	switch p.Status.Phase {
	case corev1.PodSucceeded:
		return StatusHealthy
	case corev1.PodFailed:
		return StatusCritical
	case corev1.PodUnknown:
		return StatusUnknown
	case corev1.PodPending:
		if criticalReasons[pi.Reason] || pi.Reason == "Unschedulable" {
			return StatusCritical
		}
		return StatusWarning
	}
	if criticalReasons[pi.Reason] {
		return StatusCritical
	}
	if ready < len(p.Spec.Containers) || pi.Restarts >= restartWarningThreshold {
		return StatusWarning
	}
	return StatusHealthy
}

func deploymentInfo(d *appsv1.Deployment) DeploymentInfo {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	di := DeploymentInfo{
		Namespace: d.Namespace,
		Name:      d.Name,
		Desired:   desired,
		Ready:     d.Status.ReadyReplicas,
		UpToDate:  d.Status.UpdatedReplicas,
		Available: d.Status.AvailableReplicas,
		Strategy:  string(d.Spec.Strategy.Type),
		Images:    []string{},
		CreatedAt: d.CreationTimestamp.Time,
	}
	for _, c := range d.Spec.Template.Spec.Containers {
		di.Images = append(di.Images, c.Image)
	}
	for _, c := range d.Status.Conditions {
		if c.Status != corev1.ConditionTrue && (c.Type == appsv1.DeploymentAvailable || c.Type == appsv1.DeploymentProgressing) {
			di.Message = c.Message
		}
		if c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue {
			di.Message = c.Message
		}
	}
	switch {
	case desired == 0:
		di.Status = StatusHealthy // intentionally scaled to zero
	case di.Available == 0:
		di.Status = StatusCritical
	case di.Available < desired:
		di.Status = StatusWarning
	default:
		di.Status = StatusHealthy
	}
	return di
}

func eventInfo(e *corev1.Event) EventInfo {
	last := e.LastTimestamp.Time
	if last.IsZero() {
		last = e.EventTime.Time
	}
	if last.IsZero() {
		last = e.CreationTimestamp.Time
	}
	src := e.Source.Component
	if src == "" {
		src = e.ReportingController
	}
	count := e.Count
	if count == 0 {
		count = 1
	}
	return EventInfo{
		Namespace: e.Namespace,
		Type:      e.Type,
		Reason:    e.Reason,
		Object:    e.InvolvedObject.Kind + "/" + e.InvolvedObject.Name,
		Message:   strings.TrimSpace(e.Message),
		Count:     count,
		Source:    src,
		LastSeen:  last,
	}
}
