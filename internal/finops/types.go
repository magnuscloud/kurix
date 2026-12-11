// Package finops estimates what a cluster costs and where it can cost less.
//
// Everything here is a list-price estimate built from objects Kurix reads
// (nodes, pods, volumes, Services) and usage from Prometheus or
// metrics-server. It is not the cloud bill: real billing data (Cost
// Explorer, CUR, Azure Cost Management) is a later addition. Nothing is
// written to the cluster; opportunities are recommendations only.
package finops

import "time"

// HoursPerMonth is the month length every monthly figure uses.
const HoursPerMonth = 730

// Resource identifies an object.
type Resource struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

func (r Resource) String() string {
	if r.Namespace == "" {
		return r.Kind + " " + r.Name
	}
	return r.Kind + " " + r.Namespace + "/" + r.Name
}

// Report is the whole FinOps view of one cluster.
type Report struct {
	Context     string    `json:"context"`
	Provider    string    `json:"provider"` // aws, azure or unknown
	Region      string    `json:"region,omitempty"`
	GeneratedAt time.Time `json:"generatedAt"`
	Currency    string    `json:"currency"`

	Summary       Summary         `json:"summary"`
	Namespaces    []NamespaceCost `json:"namespaces"`
	Workloads     []WorkloadCost  `json:"workloads"`
	Nodes         []NodeCost      `json:"nodes"`
	Pools         []Pool          `json:"pools"`
	Volumes       []VolumeCost    `json:"volumes"`
	LoadBalancers []LBCost        `json:"loadBalancers"`
	Opportunities []Opportunity   `json:"opportunities"`

	Settings Settings  `json:"settings"`
	Pricing  Pricing   `json:"pricing"`
	Usage    UsageInfo `json:"usage"`
	Notes    []string  `json:"notes"`
}

// Summary is the cluster's monthly estimate.
type Summary struct {
	Total        float64 `json:"total"`
	Compute      float64 `json:"compute"`
	Storage      float64 `json:"storage"`
	LoadBalancer float64 `json:"loadBalancer"`
	ControlPlane float64 `json:"controlPlane"`

	// Compute is split three ways: used by workloads, requested but not
	// used, and capacity nobody requested. They add up to Compute.
	Used          float64 `json:"used"`
	RequestedIdle float64 `json:"requestedIdle"`
	Unallocated   float64 `json:"unallocated"`
	UsageKnown    bool    `json:"usageKnown"`

	Nodes     int `json:"nodes"`
	SpotNodes int `json:"spotNodes"`

	CPUAllocatable float64 `json:"cpuAllocatable"` // cores
	CPURequested   float64 `json:"cpuRequested"`
	CPUUsed        float64 `json:"cpuUsed"`
	MemAllocatable float64 `json:"memAllocatableGiB"`
	MemRequested   float64 `json:"memRequestedGiB"`
	MemUsed        float64 `json:"memUsedGiB"`

	// SavingsTotal adds every opportunity; they overlap, so it is an upper
	// bound. SavingsConservative counts unused resources, idle workloads and
	// the larger of right-sizing and node consolidation.
	SavingsTotal        float64 `json:"savingsTotal"`
	SavingsConservative float64 `json:"savingsConservative"`
	Opportunities       int     `json:"opportunities"`
}

// NamespaceCost is one namespace's monthly estimate.
type NamespaceCost struct {
	Name          string  `json:"name"`
	Total         float64 `json:"total"`
	Compute       float64 `json:"compute"`
	Used          float64 `json:"used"`
	RequestedIdle float64 `json:"requestedIdle"`
	Storage       float64 `json:"storage"`
	LoadBalancer  float64 `json:"loadBalancer"`
	Pods          int     `json:"pods"`
	Workloads     int     `json:"workloads"`
	CPURequested  float64 `json:"cpuRequested"`
	CPUUsed       float64 `json:"cpuUsed"`
	MemRequested  float64 `json:"memRequestedGiB"`
	MemUsed       float64 `json:"memUsedGiB"`
	// Efficiency is used / requested cost, 0-100, or -1 when usage is unknown.
	Efficiency float64 `json:"efficiency"`
	Savings    float64 `json:"savings"`
	// SharePct is this namespace's share of the cluster total.
	SharePct float64 `json:"sharePct"`
}

// WorkloadCost is one workload's monthly estimate.
type WorkloadCost struct {
	Kind          string  `json:"kind"`
	Namespace     string  `json:"namespace"`
	Name          string  `json:"name"`
	Replicas      int     `json:"replicas"`
	Compute       float64 `json:"compute"`
	Used          float64 `json:"used"`
	RequestedIdle float64 `json:"requestedIdle"`
	Storage       float64 `json:"storage"`
	Total         float64 `json:"total"`
	CPURequested  float64 `json:"cpuRequested"` // cores, all replicas
	CPUUsed       float64 `json:"cpuUsed"`
	CPUP95        float64 `json:"cpuP95"`
	MemRequested  float64 `json:"memRequestedGiB"`
	MemUsed       float64 `json:"memUsedGiB"`
	MemP95        float64 `json:"memP95GiB"`
	Efficiency    float64 `json:"efficiency"`
	Savings       float64 `json:"savings"`
	NoRequests    bool    `json:"noRequests,omitempty"`
}

// NodeCost is one node's monthly estimate and how full it is.
type NodeCost struct {
	Name         string `json:"name"`
	Group        string `json:"group"`
	Provisioner  string `json:"provisioner"`
	Role         string `json:"role"` // worker or control-plane
	InstanceType string `json:"instanceType"`
	Arch         string `json:"arch,omitempty"`
	Zone         string `json:"zone,omitempty"`
	Spot         bool   `json:"spot"`
	Ready        bool   `json:"ready"`

	HourlyPrice float64 `json:"hourlyPrice"` // after discount
	ListHourly  float64 `json:"listHourly"`  // before discount
	Monthly     float64 `json:"monthly"`
	PriceSource string  `json:"priceSource"`
	Estimated   bool    `json:"estimated,omitempty"`

	Pods           int     `json:"pods"`
	CPUAllocatable float64 `json:"cpuAllocatable"`
	CPURequested   float64 `json:"cpuRequested"`
	CPUUsed        float64 `json:"cpuUsed"`
	MemAllocatable float64 `json:"memAllocatableGiB"`
	MemRequested   float64 `json:"memRequestedGiB"`
	MemUsed        float64 `json:"memUsedGiB"`
	// PackingPct is the larger of the CPU and memory request share, 0-100.
	PackingPct    float64  `json:"packingPct"`
	Used          float64  `json:"used"`
	RequestedIdle float64  `json:"requestedIdle"`
	Unallocated   float64  `json:"unallocated"`
	Flags         []string `json:"flags"`
}

// VolumeCost is one PersistentVolumeClaim.
type VolumeCost struct {
	Namespace    string  `json:"namespace"`
	Name         string  `json:"name"`
	SizeGiB      float64 `json:"sizeGiB"`
	StorageClass string  `json:"storageClass,omitempty"`
	Monthly      float64 `json:"monthly"`
	UsedBy       string  `json:"usedBy,omitempty"` // a pod that mounts it
	Unused       bool    `json:"unused"`
}

// LBCost is one Service of type LoadBalancer.
type LBCost struct {
	Namespace string  `json:"namespace"`
	Name      string  `json:"name"`
	Monthly   float64 `json:"monthly"`
	Endpoints int     `json:"endpoints"`
	Unused    bool    `json:"unused"`
}

// Opportunity types.
const (
	TypeRightsize   = "rightsize"
	TypeIdle        = "idle"
	TypeUnusedPVC   = "unused-pvc"
	TypeUnusedLB    = "unused-lb"
	TypeConsolidate = "consolidate"
	TypeSpot        = "spot"
	TypeGraviton    = "graviton"
)

// Opportunity is one way to spend less, with the evidence for it.
type Opportunity struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Title    string   `json:"title"`
	Resource Resource `json:"resource"`
	// Namespace is set when the saving belongs to one namespace.
	Namespace      string  `json:"namespace,omitempty"`
	MonthlySavings float64 `json:"monthlySavings"`
	Risk           string  `json:"risk"`       // Low, Medium, High
	Confidence     string  `json:"confidence"` // High, Medium, Low
	Priority       string  `json:"priority"`   // P1, P2, P3
	Score          float64 `json:"score"`
	Message        string  `json:"message"`
	// Evidence is the numbers the estimate is based on.
	Evidence []string `json:"evidence"`
	Action   string   `json:"action"`
	// Command is a kubectl command the operator may run. Kurix never runs it.
	Command string   `json:"command,omitempty"`
	Caveats []string `json:"caveats,omitempty"`
}

// Pricing says where prices came from.
type Pricing struct {
	Sources    []string `json:"sources"`
	Disclaimer string   `json:"disclaimer"`
}

// UsageInfo says where usage numbers came from.
type UsageInfo struct {
	Available bool   `json:"available"`
	Source    string `json:"source"` // prometheus, metrics-server or none
	Window    string `json:"window,omitempty"`
	// Confidence is High with a day of Prometheus history, Low with a single
	// metrics-server reading.
	Confidence string `json:"confidence"`
	Reason     string `json:"reason,omitempty"`
}
