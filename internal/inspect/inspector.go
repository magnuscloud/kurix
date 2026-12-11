package inspect

import (
	"context"
	"fmt"
	"github.com/magnuscloud/kurix/internal/metrics"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/explore"
)

// Inspector reads cluster state through a Kubernetes clientset.
// It is safe for concurrent use.
type Inspector struct {
	cs      kubernetes.Interface
	context string
	server  string
	now     func() time.Time
	cache   *cached // nil: always read from the API server
	ver     versionOnce
	logs    LogFunc           // nil: read logs from the API server
	stream  LogStreamFunc     // nil: stream logs from the API server
	explore *explore.Explorer // nil: no resource explorer
	metrics MetricsFunc       // nil: read the cluster's metrics API
	charts  *metrics.Service  // nil: no history charts
	extra   map[string]any
}

// New returns an Inspector. contextName and server are informational only.
func New(cs kubernetes.Interface, contextName, server string) *Inspector {
	return &Inspector{cs: cs, context: contextName, server: server, now: time.Now}
}

// Nodes lists all nodes with their health classification.
func (in *Inspector) Nodes(ctx context.Context) ([]NodeInfo, error) {
	nodes, err := in.listNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	pods, err := in.listPods(ctx, "")
	if err != nil && !apierrors.IsForbidden(err) { // pod counts are optional
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	perNode := map[string]int{}
	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName != "" && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
			perNode[p.Spec.NodeName]++
		}
	}
	out := make([]NodeInfo, 0, len(nodes))
	for i := range nodes {
		ni := nodeInfo(&nodes[i])
		ni.PodCount = perNode[ni.Name]
		out = append(out, ni)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Pods lists pods in a namespace ("" for all namespaces).
func (in *Inspector) Pods(ctx context.Context, namespace string) ([]PodInfo, error) {
	pods, err := in.listPods(ctx, namespace)
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	out := make([]PodInfo, 0, len(pods))
	for i := range pods {
		out = append(out, podInfo(&pods[i]))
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
	deps, err := in.listDeployments(ctx, namespace)
	if err != nil {
		return nil, fmt.Errorf("listing deployments: %w", err)
	}
	out := make([]DeploymentInfo, 0, len(deps))
	for i := range deps {
		out = append(out, deploymentInfo(&deps[i]))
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
	evs, err := in.listEvents(ctx, f.Namespace, f.WarningOnly)
	if err != nil {
		return nil, fmt.Errorf("listing events: %w", err)
	}
	out := make([]EventInfo, 0, len(evs))
	for i := range evs {
		e := &evs[i]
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

func (h *ClusterHealth) add(f Finding) {
	// Evidence that only repeats the message adds nothing.
	kept := f.Evidence[:0:0]
	for _, e := range f.Evidence {
		if m := strings.TrimSpace(firstMessage(e)); m == "" || !strings.Contains(f.Message, m) {
			kept = append(kept, e)
		}
	}
	f.Evidence = kept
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

// startupGrace is how long a Pending pod without an error is just starting.
const startupGrace = 90 * time.Second

func podInfo(p *corev1.Pod) PodInfo {
	pi := PodInfo{
		Namespace:  p.Namespace,
		Name:       p.Name,
		Phase:      string(p.Status.Phase),
		Reason:     p.Status.Reason,
		Message:    strings.TrimSpace(p.Status.Message),
		Node:       p.Spec.NodeName,
		PodIP:      p.Status.PodIP,
		CreatedAt:  p.CreationTimestamp.Time,
		Containers: []ContainerInfo{},
	}
	if len(p.OwnerReferences) > 0 {
		pi.Owner = p.OwnerReferences[0].Kind + "/" + p.OwnerReferences[0].Name
	}
	memLimit := map[string]string{}
	for _, c := range append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...) {
		if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
			memLimit[c.Name] = q.String()
		}
	}

	ready := 0
	// The most telling container: a waiting reason (CrashLoopBackOff,
	// ImagePullBackOff, ...) beats a terminated one, which beats the last
	// termination of a running container.
	var worst *ContainerInfo
	rank := func(c *ContainerInfo) int {
		switch {
		case c.State == "Waiting" && c.Reason != "" && c.Reason != "ContainerCreating" && c.Reason != "PodInitializing":
			return 3
		case c.State == "Terminated" && c.Reason != "Completed":
			return 2
		case c.LastReason != "" && c.LastReason != "Completed" && c.RestartCount > 0:
			return 1
		}
		return 0
	}
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		ci := ContainerInfo{Name: cs.Name, Image: cs.Image, Ready: cs.Ready, RestartCount: int(cs.RestartCount), MemoryLimit: memLimit[cs.Name]}
		switch {
		case cs.State.Waiting != nil:
			ci.State, ci.Reason, ci.Message = "Waiting", cs.State.Waiting.Reason, strings.TrimSpace(cs.State.Waiting.Message)
		case cs.State.Terminated != nil:
			t := cs.State.Terminated
			ci.State, ci.Reason, ci.Message = "Terminated", t.Reason, strings.TrimSpace(t.Message)
			ci.ExitCode = &t.ExitCode
		case cs.State.Running != nil:
			ci.State = "Running"
		}
		if t := cs.LastTerminationState.Terminated; t != nil {
			ci.LastReason = t.Reason
			if ci.ExitCode == nil {
				ci.ExitCode = &t.ExitCode
			}
		}
		pi.Restarts += ci.RestartCount
		pi.Containers = append(pi.Containers, ci)
	}
	for i := range pi.Containers {
		c := &pi.Containers[i]
		if r := rank(c); r > 0 && (worst == nil || r > rank(worst)) {
			worst = c
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Ready {
			ready++
		}
	}
	pi.Ready = fmt.Sprintf("%d/%d", ready, len(p.Spec.Containers))
	if p.Status.Phase == corev1.PodSucceeded {
		pi.Ready = "-" // finished: 0/1 ready is expected, not alarming
	}
	if worst != nil {
		// Between restarts a crash-looping container shows as Terminated
		// (Error); call it what it is.
		if worst.State == "Terminated" && worst.RestartCount >= 2 && p.Spec.RestartPolicy != corev1.RestartPolicyNever && worst.Reason != "OOMKilled" {
			worst.LastReason, worst.Reason = worst.Reason, "CrashLoopBackOff"
		}
		pi.Reason = worst.Reason
		if worst.State == "Running" || worst.Reason == "" {
			pi.Reason = worst.LastReason
		}
		pi.Message = containerMessage(worst)
	}
	if p.Status.Phase == corev1.PodPending {
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				if pi.Reason == "" {
					pi.Reason = c.Reason // typically "Unschedulable"
				}
				if pi.Message == "" {
					pi.Message = strings.TrimSpace(c.Message) // "0/3 nodes are available: 3 Insufficient cpu."
				}
			}
		}
	}
	if pi.Reason == "" && p.Status.Phase == corev1.PodRunning && ready < len(p.Spec.Containers) {
		var names []string
		for _, cs := range p.Status.ContainerStatuses {
			if !cs.Ready {
				names = append(names, cs.Name)
			}
		}
		pi.Reason = "NotReady"
		pi.Message = fmt.Sprintf("%d of %d containers not ready (%s): the readiness probe is failing or the app is still starting", len(p.Spec.Containers)-ready, len(p.Spec.Containers), strings.Join(names, ", "))
	}
	if p.DeletionTimestamp != nil {
		pi.Reason = "Terminating"
	}
	pi.Status = classifyPod(p, pi, ready)
	return pi
}

// containerMessage says in words what is wrong with a container.
func containerMessage(c *ContainerInfo) string {
	code := ""
	if c.ExitCode != nil {
		code = fmt.Sprintf("exit code %d", *c.ExitCode)
	}
	oom := c.Reason == "OOMKilled" || c.LastReason == "OOMKilled"
	switch {
	case oom:
		m := "container " + c.Name + " was OOMKilled: it used more memory than its limit"
		if c.MemoryLimit != "" {
			m += " (" + c.MemoryLimit + ")"
		}
		if c.RestartCount > 0 {
			m += fmt.Sprintf(", %d restarts", c.RestartCount)
		}
		return m
	case c.Reason == "ImagePullBackOff" || c.Reason == "ErrImagePull" || c.Reason == "InvalidImageName":
		return fmt.Sprintf("image %q cannot be pulled for container %s", c.Image, c.Name)
	case c.Reason == "CrashLoopBackOff":
		m := "container " + c.Name + " keeps crashing"
		if c.LastReason != "" || code != "" {
			m += ": last run ended with " + strings.TrimSpace(code+" ("+c.LastReason+")")
			m = strings.TrimSuffix(strings.TrimSuffix(m, " ()"), "()")
		}
		return m + fmt.Sprintf(", %d restarts", c.RestartCount)
	case c.State == "Terminated":
		m := "container " + c.Name + " exited with " + code
		if c.Reason != "" {
			m += " (" + c.Reason + ")"
		}
		if c.RestartCount > 0 {
			m += fmt.Sprintf(", %d restarts", c.RestartCount)
		}
		return m
	case c.State == "Waiting" && c.Message != "":
		return "container " + c.Name + ": " + c.Message
	case c.State == "Running" && c.LastReason != "":
		return fmt.Sprintf("container %s restarted %d times; last run ended with %s (%s)", c.Name, c.RestartCount, code, c.LastReason)
	}
	return ""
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
		// A pod that was just created is still starting (ContainerCreating,
		// pulling its image): not a problem yet.
		if !p.CreationTimestamp.IsZero() && time.Since(p.CreationTimestamp.Time) < startupGrace {
			return StatusHealthy
		}
		return StatusWarning
	}
	if criticalReasons[pi.Reason] && pi.Reason != "OOMKilled" && pi.Reason != "Error" {
		return StatusCritical
	}
	// Running now, but the last run was killed or crashed: critical only
	// if it keeps happening.
	if (pi.Reason == "OOMKilled" || pi.Reason == "Error") && (pi.Restarts >= 3 || ready < len(p.Spec.Containers)) {
		return StatusCritical
	}
	if pi.Reason == "OOMKilled" {
		return StatusWarning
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

// WithExtra attaches an optional capability (FinOps usage in the demo) that
// packages above inspect look up by name. It returns the inspector.
func (in *Inspector) WithExtra(name string, v any) *Inspector {
	if in.extra == nil {
		in.extra = map[string]any{}
	}
	in.extra[name] = v
	return in
}

// Extra returns a capability attached with WithExtra, or nil.
func (in *Inspector) Extra(name string) any { return in.extra[name] }

// PodMetrics reads pod usage in a namespace from the metrics API
// (metrics-server), or from the demo's stand-in.
func (in *Inspector) PodMetrics(ctx context.Context, ns string) ([]PodMetrics, error) {
	read := in.metrics
	if read == nil {
		read = in.clusterMetrics
	}
	return read(ctx, ns)
}
