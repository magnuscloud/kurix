// Package rca finds the probable root cause of a failing workload.
//
// It works in four deterministic steps and never calls an AI model:
//
//  1. Detect: the workload's pods and status show a symptom
//     (CrashLoopBackOff, OOMKilled, Pending, ...).
//  2. Collect evidence: current and previous container logs (with the
//     error lines picked out), Warning events, pod and container status,
//     the rollout history with a diff of what the latest revision changed,
//     and related objects (Services and their endpoints, referenced
//     ConfigMaps and Secrets, volume claims, the node).
//  3. Match rules: each rule tests one hypothesis against that evidence
//     and, when it holds, returns a cause with a confidence level and the
//     exact log lines, events or diff entries that support it. When no
//     rule matches, the verdict is "unknown": Kurix does not guess.
//  4. Recommend: every cause carries suggested fixes. They are text only;
//     Kurix never runs them.
//
// Everything here is read-only (GET and LIST). Secret values are never
// read into the report: only the names of a Secret's keys.
package rca

import (
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// Target names the workload to diagnose.
type Target struct {
	Kind      string `json:"kind"` // Deployment, StatefulSet, DaemonSet, Job, CronJob or Pod
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func (t Target) String() string { return t.Namespace + "/" + t.Kind + "/" + t.Name }

// Confidence says how strongly the evidence supports a cause.
type Confidence string

const (
	// High: the evidence states the cause directly (an OOMKilled status,
	// a "secret not found" event) or two independent sources agree (a
	// connection error in the logs and the rollout that changed that host).
	High Confidence = "High"
	// Medium: one clear signal points at the cause.
	Medium Confidence = "Medium"
	// Low: the signal fits the cause but also fits others.
	Low Confidence = "Low"
)

func (c Confidence) rank() int {
	switch c {
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	}
	return 0
}

// Verdict summarises the outcome of a diagnosis.
type Verdict string

const (
	VerdictHealthy Verdict = "healthy" // no symptom found
	VerdictFound   Verdict = "found"   // at least one cause matched
	VerdictUnknown Verdict = "unknown" // a symptom, but no rule matched
)

// Report is the result of diagnosing one workload.
type Report struct {
	Target      Target         `json:"target"`
	Context     string         `json:"context,omitempty"`
	GeneratedAt time.Time      `json:"generatedAt"`
	Status      inspect.Status `json:"status"`
	// Symptoms are what was detected, in words.
	Symptoms []string `json:"symptoms"`
	Verdict  Verdict  `json:"verdict"`
	// Summary is one sentence: the most likely cause, or why it is unknown.
	Summary string `json:"summary"`
	// Causes are the matched hypotheses, most confident first.
	Causes   []Cause  `json:"causes"`
	Evidence Evidence `json:"evidence"`
	// Checked lists what the rule engine tested, so "unknown" is
	// accountable.
	Checked []string `json:"checked"`
	// Notes are things Kurix could not collect (permissions, missing logs).
	Notes []string `json:"notes,omitempty"`
}

// Cause is a hypothesis the evidence supports.
type Cause struct {
	ID         string     `json:"id"` // stable rule id, e.g. dependency.endpoint-changed
	Title      string     `json:"title"`
	Category   string     `json:"category"` // Dependency, Resources, Image, Configuration, Scheduling, Probes, Application, Node, Storage, Rollout
	Confidence Confidence `json:"confidence"`
	// Explanation says why the evidence leads to this cause.
	Explanation string     `json:"explanation"`
	Citations   []Citation `json:"citations"`
	Fixes       []Fix      `json:"fixes"`
}

// Citation points at one piece of evidence.
type Citation struct {
	// Source is log, previous-log, event, status, rollout or related.
	Source string `json:"source"`
	// Ref says where: "pod x / container y, line 41", "revision 3 → 4".
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// Fix is a suggested remediation. Kurix never applies it; Phase 5 adds
// approval-based remediation.
type Fix struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Command is an example the operator may run after review.
	Command string `json:"command,omitempty"`
}

// Evidence is everything collected for the diagnosis.
type Evidence struct {
	Workload *WorkloadStatus     `json:"workload,omitempty"`
	Pods     []PodEvidence       `json:"pods"`
	Events   []inspect.EventInfo `json:"events"`
	Rollout  *Rollout            `json:"rollout,omitempty"`
	Related  Related             `json:"related"`
}

// WorkloadStatus is the controller's own view.
type WorkloadStatus struct {
	Desired    int32    `json:"desired"`
	Ready      int32    `json:"ready"`
	Updated    int32    `json:"updated"`
	Available  int32    `json:"available"`
	Conditions []string `json:"conditions,omitempty"` // "Progressing=False ProgressDeadlineExceeded: ..."
}

// PodEvidence is one pod's status and logs.
type PodEvidence struct {
	Pod  inspect.PodInfo `json:"pod"`
	Logs []ContainerLog  `json:"logs"`
	// Requests are the containers' resource requests and limits.
	Resources []ContainerResources `json:"resources,omitempty"`
}

// ContainerResources are one container's requests and limits.
type ContainerResources struct {
	Container     string `json:"container"`
	CPURequest    string `json:"cpuRequest,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
	CPULimit      string `json:"cpuLimit,omitempty"`
	MemoryLimit   string `json:"memoryLimit,omitempty"`
}

// ContainerLog is a container's recent log, reduced to what matters.
type ContainerLog struct {
	Container string `json:"container"`
	Previous  bool   `json:"previous"` // the last terminated run
	Lines     int    `json:"lines"`    // lines read
	// ErrorLines are the lines that look like errors, de-duplicated.
	ErrorLines []LogLine `json:"errorLines"`
	// Tail is the last few lines, for context.
	Tail  []string `json:"tail"`
	Error string   `json:"error,omitempty"` // why the log could not be read
}

// LogLine is a numbered log line (1 = first line read).
type LogLine struct {
	N      int    `json:"n"`
	Text   string `json:"text"`
	Repeat int    `json:"repeat,omitempty"` // further identical lines
}

// Rollout is the workload's revision history and what the latest
// revision changed.
type Rollout struct {
	Current  Revision   `json:"current"`
	Previous *Revision  `json:"previous,omitempty"`
	History  []Revision `json:"history"`
	// Changes are the pod template differences from Previous to Current.
	Changes []Change `json:"changes"`
}

// Revision is one rollout revision.
type Revision struct {
	Number    int64     `json:"number"`
	Name      string    `json:"name"` // ReplicaSet or ControllerRevision
	CreatedAt time.Time `json:"createdAt"`
	Images    []string  `json:"images"`
	Replicas  int32     `json:"replicas"`
	Ready     int32     `json:"ready"`
	// ChangeCause is the kubernetes.io/change-cause annotation.
	ChangeCause string `json:"changeCause,omitempty"`
}

// Change is one pod template difference between two revisions.
type Change struct {
	// Field is image, env, envFrom, command, args, resources, probe,
	// ports, volume, serviceAccount, nodeSelector or other.
	Field     string `json:"field"`
	Container string `json:"container,omitempty"`
	Key       string `json:"key,omitempty"` // env var name, resource name, probe type
	From      string `json:"from"`
	To        string `json:"to"`
}

// Related are objects the workload depends on.
type Related struct {
	Services   []ServiceRef       `json:"services,omitempty"`
	ConfigMaps []ConfigMapRef     `json:"configMaps,omitempty"`
	Secrets    []SecretRef        `json:"secrets,omitempty"`
	Claims     []ClaimRef         `json:"claims,omitempty"`
	Nodes      []inspect.NodeInfo `json:"nodes,omitempty"`
	// Hosts are the endpoints the logs or env mention, looked up.
	Hosts []HostRef `json:"hosts,omitempty"`
}

// ServiceRef is a Service and how many endpoints are ready.
type ServiceRef struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Ports     string `json:"ports"`
	Ready     int    `json:"ready"`
	NotReady  int    `json:"notReady"`
	// Selects says the Service selects this workload's pods.
	Selects bool `json:"selects"`
}

// ConfigMapRef is a referenced ConfigMap.
type ConfigMapRef struct {
	Name      string    `json:"name"`
	Exists    bool      `json:"exists"`
	Keys      []string  `json:"keys,omitempty"`
	Missing   []string  `json:"missingKeys,omitempty"` // referenced but absent
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
	// Values of short single-line keys, with credentials masked.
	Values map[string]string `json:"values,omitempty"`
}

// SecretRef is a referenced Secret: key names only, never values.
type SecretRef struct {
	Name     string   `json:"name"`
	Exists   bool     `json:"exists"`
	Readable bool     `json:"readable"`
	Keys     []string `json:"keys,omitempty"`
	Missing  []string `json:"missingKeys,omitempty"`
}

// ClaimRef is a PersistentVolumeClaim a pod mounts.
type ClaimRef struct {
	Name         string `json:"name"`
	Phase        string `json:"phase"`
	StorageClass string `json:"storageClass,omitempty"`
	Volume       string `json:"volume,omitempty"`
}

// HostRef is a host name found in the logs or env, resolved against the
// cluster's Services.
type HostRef struct {
	Host string `json:"host"`
	Port string `json:"port,omitempty"`
	// InCluster says the name looks like a Service (name, name.ns,
	// name.ns.svc...).
	InCluster bool   `json:"inCluster"`
	Service   string `json:"service,omitempty"` // namespace/name when it exists
	Exists    bool   `json:"exists"`
	Ready     int    `json:"ready"`
}
