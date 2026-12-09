// Package inspect collects read-only views of cluster state.
//
// Every function in this package only issues GET/LIST calls against the
// Kubernetes API. Write operations belong to the future remediation module
// and must always go through an explicit approval workflow.
package inspect

import "time"

// Status is a coarse traffic-light classification used across all views.
type Status string

const (
	StatusHealthy  Status = "Healthy"
	StatusWarning  Status = "Warning"
	StatusCritical Status = "Critical"
	StatusUnknown  Status = "Unknown"
)

// worse returns the more severe of two statuses.
func worse(a, b Status) Status {
	rank := map[Status]int{StatusHealthy: 0, StatusUnknown: 1, StatusWarning: 2, StatusCritical: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// ClusterHealth is the top-level summary shown on the dashboard and by
// `kurix health`.
type ClusterHealth struct {
	Context       string            `json:"context"`
	Server        string            `json:"server"`
	Version       string            `json:"version"`
	Status        Status            `json:"status"`
	GeneratedAt   time.Time         `json:"generatedAt"`
	Nodes         NodeSummary       `json:"nodes"`
	Pods          PodSummary        `json:"pods"`
	Deployments   DeploymentSummary `json:"deployments"`
	Namespaces    []NamespaceHealth `json:"namespaces"`
	WarningEvents int               `json:"warningEvents"`
	Findings      []Finding         `json:"findings"`
}

// Finding is a single observation that explains why something is not
// healthy. Phase 2 diagnostics will build on this structure.
type Finding struct {
	Severity Status `json:"severity"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Message  string `json:"message"`
}

type NodeSummary struct {
	Total    int `json:"total"`
	Ready    int `json:"ready"`
	NotReady int `json:"notReady"`
	Pressure int `json:"pressure"`
	Cordoned int `json:"cordoned"`
}

type PodSummary struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Unhealthy int `json:"unhealthy"`
	Restarts  int `json:"restarts"`
}

type DeploymentSummary struct {
	Total       int `json:"total"`
	Available   int `json:"available"`
	Degraded    int `json:"degraded"`
	Unavailable int `json:"unavailable"`
}

// NamespaceHealth rolls up pod and deployment state per namespace.
type NamespaceHealth struct {
	Name               string `json:"name"`
	Status             Status `json:"status"`
	Pods               int    `json:"pods"`
	UnhealthyPods      int    `json:"unhealthyPods"`
	Deployments        int    `json:"deployments"`
	UnavailableDeploys int    `json:"unavailableDeployments"`
}

// NodeInfo describes a single node.
type NodeInfo struct {
	Name           string            `json:"name"`
	Status         Status            `json:"status"`
	Ready          bool              `json:"ready"`
	Roles          []string          `json:"roles"`
	Unschedulable  bool              `json:"unschedulable"`
	Conditions     []string          `json:"conditions"` // active pressure conditions
	KubeletVersion string            `json:"kubeletVersion"`
	OSImage        string            `json:"osImage"`
	InternalIP     string            `json:"internalIP"`
	CPUCapacity    string            `json:"cpuCapacity"`
	MemoryCapacity string            `json:"memoryCapacity"`
	CPUAllocatable string            `json:"cpuAllocatable"`
	MemAllocatable string            `json:"memoryAllocatable"`
	PodCount       int               `json:"podCount"`
	Labels         map[string]string `json:"labels,omitempty"`
	CreatedAt      time.Time         `json:"createdAt"`
}

// PodInfo describes a single pod.
type PodInfo struct {
	Namespace  string          `json:"namespace"`
	Name       string          `json:"name"`
	Status     Status          `json:"status"`
	Phase      string          `json:"phase"`
	Reason     string          `json:"reason"` // most relevant waiting/terminated reason, e.g. CrashLoopBackOff
	Ready      string          `json:"ready"`  // "1/2"
	Restarts   int             `json:"restarts"`
	Node       string          `json:"node"`
	PodIP      string          `json:"podIP"`
	Owner      string          `json:"owner"`
	Containers []ContainerInfo `json:"containers"`
	CreatedAt  time.Time       `json:"createdAt"`
}

type ContainerInfo struct {
	Name         string `json:"name"`
	Image        string `json:"image"`
	Ready        bool   `json:"ready"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	RestartCount int    `json:"restartCount"`
	LastReason   string `json:"lastTerminationReason,omitempty"`
}

// DeploymentInfo describes a single deployment.
type DeploymentInfo struct {
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Status    Status    `json:"status"`
	Desired   int32     `json:"desired"`
	Ready     int32     `json:"ready"`
	UpToDate  int32     `json:"upToDate"`
	Available int32     `json:"available"`
	Strategy  string    `json:"strategy"`
	Images    []string  `json:"images"`
	Message   string    `json:"message,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// EventInfo describes a Kubernetes event.
type EventInfo struct {
	Namespace string    `json:"namespace"`
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	Object    string    `json:"object"` // Kind/name
	Message   string    `json:"message"`
	Count     int32     `json:"count"`
	Source    string    `json:"source"`
	LastSeen  time.Time `json:"lastSeen"`
}
