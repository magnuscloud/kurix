package inspect

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
)

// The per-tab sections of the namespace detail view. Each is loaded on its
// own when its tab opens, with cache-served lists (resourceVersion 0), so
// opening a namespace stays cheap over a slow tunnel. Everything is a LIST
// or GET; Secret and ConfigMap values are never sent to the browser.

// Section names accepted by NamespaceSection.
const (
	SectionConfig  = "config"
	SectionNetwork = "network"
	SectionStorage = "storage"
	SectionAccess  = "access"
	SectionUsage   = "usage"
)

// ErrUnknownSection is returned for a section name that does not exist.
var ErrUnknownSection = fmt.Errorf("unknown namespace section")

// NamespaceSection returns one section of a namespace's detail.
func (in *Inspector) NamespaceSection(ctx context.Context, name, section string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, nsReadTimeout)
	defer cancel()
	switch section {
	case SectionConfig:
		return in.nsConfig(ctx, name)
	case SectionNetwork:
		return in.nsNetwork(ctx, name)
	case SectionStorage:
		return in.nsStorage(ctx, name)
	case SectionAccess:
		return in.nsAccess(ctx, name)
	case SectionUsage:
		return in.nsUsage(ctx, name)
	}
	return nil, ErrUnknownSection
}

// ---- ConfigMaps and Secrets ----------------------------------------------

// ConfigItem is a ConfigMap or Secret: names, keys and sizes only.
type ConfigItem struct {
	Name string   `json:"name"`
	Type string   `json:"type,omitempty"` // Secret type
	Keys []string `json:"keys"`
	// Bytes is the total size of the values; the values themselves are
	// never read out.
	Bytes     int       `json:"bytes"`
	UsedBy    []string  `json:"usedBy"` // pods that reference it
	Immutable bool      `json:"immutable,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// NamespaceConfig is the "config" section.
type NamespaceConfig struct {
	ConfigMaps []ConfigItem `json:"configMaps"`
	Secrets    []ConfigItem `json:"secrets"`
	Unreadable []string     `json:"unreadable,omitempty"`
}

func (in *Inspector) nsConfig(ctx context.Context, ns string) (*NamespaceConfig, error) {
	out := &NamespaceConfig{ConfigMaps: []ConfigItem{}, Secrets: []ConfigItem{}}
	cmUse, secUse := map[string]map[string]bool{}, map[string]map[string]bool{}
	mark := func(m map[string]map[string]bool, name, pod string) {
		if name == "" {
			return
		}
		if m[name] == nil {
			m[name] = map[string]bool{}
		}
		m[name][pod] = true
	}
	if pods, err := in.nsPods(ctx, ns); err == nil {
		for i := range pods {
			p := &pods[i]
			for _, v := range p.Spec.Volumes {
				if v.ConfigMap != nil {
					mark(cmUse, v.ConfigMap.Name, p.Name)
				}
				if v.Secret != nil {
					mark(secUse, v.Secret.SecretName, p.Name)
				}
				if v.Projected != nil {
					for _, s := range v.Projected.Sources {
						if s.ConfigMap != nil {
							mark(cmUse, s.ConfigMap.Name, p.Name)
						}
						if s.Secret != nil {
							mark(secUse, s.Secret.Name, p.Name)
						}
					}
				}
			}
			for _, c := range append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...) {
				for _, e := range c.EnvFrom {
					if e.ConfigMapRef != nil {
						mark(cmUse, e.ConfigMapRef.Name, p.Name)
					}
					if e.SecretRef != nil {
						mark(secUse, e.SecretRef.Name, p.Name)
					}
				}
				for _, e := range c.Env {
					if e.ValueFrom == nil {
						continue
					}
					if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
						mark(cmUse, r.Name, p.Name)
					}
					if r := e.ValueFrom.SecretKeyRef; r != nil {
						mark(secUse, r.Name, p.Name)
					}
				}
			}
			for _, s := range p.Spec.ImagePullSecrets {
				mark(secUse, s.Name, p.Name)
			}
		}
	}
	users := func(m map[string]bool) []string {
		l := make([]string, 0, len(m))
		for k := range m {
			l = append(l, k)
		}
		sort.Strings(l)
		return l
	}
	if l, err := in.cs.CoreV1().ConfigMaps(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("config maps", err))
	} else {
		for i := range l.Items {
			c := &l.Items[i]
			it := ConfigItem{Name: c.Name, Keys: []string{}, UsedBy: users(cmUse[c.Name]), CreatedAt: c.CreationTimestamp.Time, Immutable: c.Immutable != nil && *c.Immutable}
			for k, v := range c.Data {
				it.Keys, it.Bytes = append(it.Keys, k), it.Bytes+len(v)
			}
			for k, v := range c.BinaryData {
				it.Keys, it.Bytes = append(it.Keys, k), it.Bytes+len(v)
			}
			sort.Strings(it.Keys)
			out.ConfigMaps = append(out.ConfigMaps, it)
		}
	}
	if l, err := in.cs.CoreV1().Secrets(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("secrets", err))
	} else {
		for i := range l.Items {
			s := &l.Items[i]
			it := ConfigItem{Name: s.Name, Type: string(s.Type), Keys: []string{}, UsedBy: users(secUse[s.Name]), CreatedAt: s.CreationTimestamp.Time, Immutable: s.Immutable != nil && *s.Immutable}
			for k, v := range s.Data {
				it.Keys, it.Bytes = append(it.Keys, k), it.Bytes+len(v)
			}
			sort.Strings(it.Keys)
			out.Secrets = append(out.Secrets, it)
		}
	}
	sort.Slice(out.ConfigMaps, func(i, j int) bool { return out.ConfigMaps[i].Name < out.ConfigMaps[j].Name })
	sort.Slice(out.Secrets, func(i, j int) bool { return out.Secrets[i].Name < out.Secrets[j].Name })
	return out, nil
}

func unreadable(what string, err error) string {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return what
	}
	return what + " (" + err.Error() + ")"
}

// ---- Ingresses and NetworkPolicies ----------------------------------------

// IngressInfo is an Ingress.
type IngressInfo struct {
	Name    string   `json:"name"`
	Class   string   `json:"class,omitempty"`
	Hosts   []string `json:"hosts"`
	Rules   []string `json:"rules"` // "host/path -> service:port"
	TLS     []string `json:"tls"`   // secrets holding certificates
	Address []string `json:"address"`
	// Warnings are things visible in the object itself, e.g. a backend
	// Service that does not exist.
	Warnings  []string  `json:"warnings,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// NetworkPolicyInfo is a NetworkPolicy.
type NetworkPolicyInfo struct {
	Name         string    `json:"name"`
	PodSelector  string    `json:"podSelector"` // "all pods" when empty
	Types        []string  `json:"types"`
	IngressRules int       `json:"ingressRules"`
	EgressRules  int       `json:"egressRules"`
	CreatedAt    time.Time `json:"createdAt"`
}

// NamespaceNetwork is the "network" section.
type NamespaceNetwork struct {
	Ingresses  []IngressInfo       `json:"ingresses"`
	Policies   []NetworkPolicyInfo `json:"policies"`
	Unreadable []string            `json:"unreadable,omitempty"`
}

func (in *Inspector) nsNetwork(ctx context.Context, ns string) (*NamespaceNetwork, error) {
	out := &NamespaceNetwork{Ingresses: []IngressInfo{}, Policies: []NetworkPolicyInfo{}}
	svcs := map[string]bool{}
	svcKnown := false
	if l, err := in.cs.CoreV1().Services(ns).List(ctx, cheapList); err == nil {
		svcKnown = true
		for i := range l.Items {
			svcs[l.Items[i].Name] = true
		}
	}
	if l, err := in.cs.NetworkingV1().Ingresses(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("ingresses", err))
	} else {
		for i := range l.Items {
			g := &l.Items[i]
			it := IngressInfo{Name: g.Name, Hosts: []string{}, Rules: []string{}, TLS: []string{}, Address: []string{}, CreatedAt: g.CreationTimestamp.Time}
			if g.Spec.IngressClassName != nil {
				it.Class = *g.Spec.IngressClassName
			} else if c := g.Annotations["kubernetes.io/ingress.class"]; c != "" {
				it.Class = c
			}
			backend := func(host, path string, b networkingv1.IngressBackend) {
				if b.Service == nil {
					it.Rules = append(it.Rules, host+path+" -> resource backend")
					return
				}
				port := b.Service.Port.Name
				if port == "" {
					port = fmt.Sprint(b.Service.Port.Number)
				}
				it.Rules = append(it.Rules, fmt.Sprintf("%s%s -> %s:%s", host, path, b.Service.Name, port))
				if svcKnown && !svcs[b.Service.Name] {
					it.Warnings = append(it.Warnings, fmt.Sprintf("backend Service %q does not exist", b.Service.Name))
				}
			}
			if g.Spec.DefaultBackend != nil {
				backend("(default)", "", *g.Spec.DefaultBackend)
			}
			for _, r := range g.Spec.Rules {
				host := r.Host
				if host == "" {
					host = "*"
				} else {
					it.Hosts = append(it.Hosts, host)
				}
				if r.HTTP != nil {
					for _, p := range r.HTTP.Paths {
						backend(host, p.Path, p.Backend)
					}
				}
			}
			for _, t := range g.Spec.TLS {
				if t.SecretName != "" {
					it.TLS = append(it.TLS, t.SecretName)
				}
			}
			for _, a := range g.Status.LoadBalancer.Ingress {
				it.Address = append(it.Address, firstNonEmpty(a.Hostname, a.IP))
			}
			if len(it.Address) == 0 {
				it.Warnings = append(it.Warnings, "no load balancer address assigned yet")
			}
			out.Ingresses = append(out.Ingresses, it)
		}
	}
	if l, err := in.cs.NetworkingV1().NetworkPolicies(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("network policies", err))
	} else {
		for i := range l.Items {
			p := &l.Items[i]
			pi := NetworkPolicyInfo{Name: p.Name, PodSelector: "all pods", Types: []string{}, IngressRules: len(p.Spec.Ingress),
				EgressRules: len(p.Spec.Egress), CreatedAt: p.CreationTimestamp.Time}
			if s := metaSelector(p.Spec.PodSelector.MatchLabels); s != "" {
				pi.PodSelector = s
			}
			for _, t := range p.Spec.PolicyTypes {
				pi.Types = append(pi.Types, string(t))
			}
			out.Policies = append(out.Policies, pi)
		}
	}
	sort.Slice(out.Ingresses, func(i, j int) bool { return out.Ingresses[i].Name < out.Ingresses[j].Name })
	sort.Slice(out.Policies, func(i, j int) bool { return out.Policies[i].Name < out.Policies[j].Name })
	return out, nil
}

func metaSelector(m map[string]string) string { return selectorString(m) }

// ---- Storage --------------------------------------------------------------

// VolumeClaimInfo is a PersistentVolumeClaim and the volume bound to it.
type VolumeClaimInfo struct {
	Name          string    `json:"name"`
	Status        Status    `json:"status"`
	Phase         string    `json:"phase"`
	StorageClass  string    `json:"storageClass,omitempty"`
	Capacity      string    `json:"capacity,omitempty"`
	Requested     string    `json:"requested,omitempty"`
	AccessModes   []string  `json:"accessModes"`
	Volume        string    `json:"volume,omitempty"` // bound PV; links to the explorer
	ReclaimPolicy string    `json:"reclaimPolicy,omitempty"`
	Source        string    `json:"source,omitempty"` // e.g. CSI driver
	UsedBy        []string  `json:"usedBy"`
	CreatedAt     time.Time `json:"createdAt"`
}

// NamespaceStorage is the "storage" section.
type NamespaceStorage struct {
	Claims     []VolumeClaimInfo `json:"claims"`
	Unreadable []string          `json:"unreadable,omitempty"`
}

func (in *Inspector) nsStorage(ctx context.Context, ns string) (*NamespaceStorage, error) {
	out := &NamespaceStorage{Claims: []VolumeClaimInfo{}}
	l, err := in.cs.CoreV1().PersistentVolumeClaims(ns).List(ctx, cheapList)
	if err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("persistent volume claims", err))
		return out, nil
	}
	users := map[string][]string{}
	if pods, perr := in.nsPods(ctx, ns); perr == nil {
		for i := range pods {
			for _, v := range pods[i].Spec.Volumes {
				if v.PersistentVolumeClaim != nil {
					users[v.PersistentVolumeClaim.ClaimName] = append(users[v.PersistentVolumeClaim.ClaimName], pods[i].Name)
				}
			}
		}
	}
	pvs := map[string]corev1.PersistentVolume{}
	if len(l.Items) > 0 {
		if pl, perr := in.cs.CoreV1().PersistentVolumes().List(ctx, cheapList); perr == nil {
			for i := range pl.Items {
				pvs[pl.Items[i].Name] = pl.Items[i]
			}
		} else {
			out.Unreadable = append(out.Unreadable, unreadable("persistent volumes", perr))
		}
	}
	for i := range l.Items {
		c := &l.Items[i]
		ci := VolumeClaimInfo{Name: c.Name, Phase: string(c.Status.Phase), Volume: c.Spec.VolumeName, AccessModes: []string{},
			UsedBy: users[c.Name], CreatedAt: c.CreationTimestamp.Time}
		if ci.UsedBy == nil {
			ci.UsedBy = []string{}
		}
		if c.Spec.StorageClassName != nil {
			ci.StorageClass = *c.Spec.StorageClassName
		}
		if q, ok := c.Status.Capacity[corev1.ResourceStorage]; ok {
			ci.Capacity = q.String()
		}
		if q, ok := c.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			ci.Requested = q.String()
		}
		for _, m := range c.Spec.AccessModes {
			ci.AccessModes = append(ci.AccessModes, string(m))
		}
		switch c.Status.Phase {
		case corev1.ClaimBound:
			ci.Status = StatusHealthy
		case corev1.ClaimLost:
			ci.Status = StatusCritical
		default:
			ci.Status = StatusWarning
		}
		if pv, ok := pvs[c.Spec.VolumeName]; ok {
			ci.ReclaimPolicy = string(pv.Spec.PersistentVolumeReclaimPolicy)
			switch {
			case pv.Spec.CSI != nil:
				ci.Source = "CSI " + pv.Spec.CSI.Driver
			case pv.Spec.AWSElasticBlockStore != nil:
				ci.Source = "AWS EBS"
			case pv.Spec.AzureDisk != nil:
				ci.Source = "Azure Disk"
			case pv.Spec.NFS != nil:
				ci.Source = "NFS " + pv.Spec.NFS.Server
			case pv.Spec.HostPath != nil:
				ci.Source = "hostPath"
			}
		}
		out.Claims = append(out.Claims, ci)
	}
	sort.Slice(out.Claims, func(i, j int) bool { return out.Claims[i].Name < out.Claims[j].Name })
	return out, nil
}

// ---- RBAC -----------------------------------------------------------------

// BindingInfo is a RoleBinding, or a ClusterRoleBinding that applies here.
type BindingInfo struct {
	Name string `json:"name"`
	// Scope is "namespace" for a RoleBinding and "cluster" for a
	// ClusterRoleBinding that also applies to this namespace.
	Scope     string    `json:"scope"`
	Role      string    `json:"role"` // Kind/name
	Subjects  []string  `json:"subjects"`
	CreatedAt time.Time `json:"createdAt"`
}

// NamespaceAccess is the "access" section.
type NamespaceAccess struct {
	Bindings        []BindingInfo `json:"bindings"`
	ServiceAccounts []string      `json:"serviceAccounts"`
	Unreadable      []string      `json:"unreadable,omitempty"`
}

func subjectText(s rbacv1.Subject) string {
	if s.Kind == rbacv1.ServiceAccountKind {
		return "ServiceAccount " + s.Namespace + "/" + s.Name
	}
	return s.Kind + " " + s.Name
}

func (in *Inspector) nsAccess(ctx context.Context, ns string) (*NamespaceAccess, error) {
	out := &NamespaceAccess{Bindings: []BindingInfo{}, ServiceAccounts: []string{}}
	if l, err := in.cs.RbacV1().RoleBindings(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("role bindings", err))
	} else {
		for i := range l.Items {
			b := &l.Items[i]
			bi := BindingInfo{Name: b.Name, Scope: "namespace", Role: b.RoleRef.Kind + "/" + b.RoleRef.Name, Subjects: []string{}, CreatedAt: b.CreationTimestamp.Time}
			for _, s := range b.Subjects {
				if s.Kind == rbacv1.ServiceAccountKind && s.Namespace == "" {
					s.Namespace = ns
				}
				bi.Subjects = append(bi.Subjects, subjectText(s))
			}
			out.Bindings = append(out.Bindings, bi)
		}
	}
	if l, err := in.cs.RbacV1().ClusterRoleBindings().List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("cluster role bindings", err))
	} else {
		for i := range l.Items {
			b := &l.Items[i]
			bi := BindingInfo{Name: b.Name, Scope: "cluster", Role: b.RoleRef.Kind + "/" + b.RoleRef.Name, Subjects: []string{}, CreatedAt: b.CreationTimestamp.Time}
			for _, s := range b.Subjects {
				// Only subjects that reach this namespace: its own service
				// accounts, and the groups that every service account or
				// every user belongs to.
				applies := (s.Kind == rbacv1.ServiceAccountKind && s.Namespace == ns) ||
					(s.Kind == rbacv1.GroupKind && (s.Name == "system:serviceaccounts" || s.Name == "system:serviceaccounts:"+ns ||
						s.Name == "system:authenticated" || s.Name == "system:unauthenticated"))
				if applies {
					bi.Subjects = append(bi.Subjects, subjectText(s))
				}
			}
			if len(bi.Subjects) > 0 {
				out.Bindings = append(out.Bindings, bi)
			}
		}
	}
	if l, err := in.cs.CoreV1().ServiceAccounts(ns).List(ctx, cheapList); err != nil {
		out.Unreadable = append(out.Unreadable, unreadable("service accounts", err))
	} else {
		for i := range l.Items {
			out.ServiceAccounts = append(out.ServiceAccounts, l.Items[i].Name)
		}
		sort.Strings(out.ServiceAccounts)
	}
	sort.Slice(out.Bindings, func(i, j int) bool {
		if out.Bindings[i].Scope != out.Bindings[j].Scope {
			return out.Bindings[i].Scope < out.Bindings[j].Scope
		}
		return out.Bindings[i].Name < out.Bindings[j].Name
	})
	return out, nil
}

// ---- Usage (metrics-server) -----------------------------------------------

// MetricsFunc reads pod usage for a namespace, e.g. from metrics-server.
type MetricsFunc func(ctx context.Context, namespace string) ([]PodMetrics, error)

// PodMetrics is the measured usage of a pod's containers.
type PodMetrics struct {
	Name       string             `json:"name"`
	Containers []ContainerMetrics `json:"containers"`
}

// ContainerMetrics is one container's measured usage.
type ContainerMetrics struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

// WithMetrics makes the inspector read usage through f instead of the
// cluster's metrics API. It returns the inspector for chaining.
func (in *Inspector) WithMetrics(f MetricsFunc) *Inspector {
	in.metrics = f
	return in
}

// UsageRow is a container's usage against what it requested and may use.
type UsageRow struct {
	Pod       string `json:"pod"`
	Container string `json:"container"`
	CPUMilli  int64  `json:"cpuMilli"`
	MemBytes  int64  `json:"memBytes"`
	CPUReq    int64  `json:"cpuRequestMilli"`
	CPULimit  int64  `json:"cpuLimitMilli"`
	MemReq    int64  `json:"memRequestBytes"`
	MemLimit  int64  `json:"memLimitBytes"`
	// Notes: "over request", "near limit", "no limit set", ...
	Notes []string `json:"notes"`
}

// NamespaceUsage is the "usage" section.
type NamespaceUsage struct {
	// Available is false when the cluster has no metrics API (no
	// metrics-server) or Kurix may not read it; Reason says why.
	Available bool       `json:"available"`
	Reason    string     `json:"reason,omitempty"`
	Rows      []UsageRow `json:"rows"`
	TotalCPU  int64      `json:"totalCpuMilli"`
	TotalMem  int64      `json:"totalMemBytes"`
}

func (in *Inspector) nsUsage(ctx context.Context, ns string) (*NamespaceUsage, error) {
	out := &NamespaceUsage{Rows: []UsageRow{}}
	read := in.metrics
	if read == nil {
		read = in.clusterMetrics
	}
	pm, err := read(ctx, ns)
	if err != nil {
		switch {
		case apierrors.IsNotFound(err) || apierrors.IsServiceUnavailable(err):
			out.Reason = "This cluster has no metrics API. Install metrics-server to see CPU and memory usage."
		case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
			out.Reason = "Kurix may not read pod metrics with these credentials."
		default:
			out.Reason = "Could not read pod metrics: " + err.Error()
		}
		return out, nil
	}
	out.Available = true
	pods, _ := in.nsPods(ctx, ns)
	spec := map[string]corev1.Container{}
	for i := range pods {
		for _, c := range pods[i].Spec.Containers {
			spec[pods[i].Name+"/"+c.Name] = c
		}
	}
	for _, p := range pm {
		for _, c := range p.Containers {
			cpu, mem := resource.MustParse(orZero(c.CPU)), resource.MustParse(orZero(c.Memory))
			r := UsageRow{Pod: p.Name, Container: c.Name, CPUMilli: cpu.MilliValue(), MemBytes: mem.Value(), Notes: []string{}}
			if sc, ok := spec[p.Name+"/"+c.Name]; ok {
				r.CPUReq, r.CPULimit = sc.Resources.Requests.Cpu().MilliValue(), sc.Resources.Limits.Cpu().MilliValue()
				r.MemReq, r.MemLimit = sc.Resources.Requests.Memory().Value(), sc.Resources.Limits.Memory().Value()
			}
			if r.MemLimit > 0 && r.MemBytes*100 >= r.MemLimit*90 {
				r.Notes = append(r.Notes, "memory near limit")
			}
			if r.CPULimit > 0 && r.CPUMilli*100 >= r.CPULimit*90 {
				r.Notes = append(r.Notes, "CPU near limit (throttling likely)")
			}
			if r.MemReq > 0 && r.MemBytes > r.MemReq {
				r.Notes = append(r.Notes, "memory above request")
			}
			if r.CPUReq > 0 && r.CPUMilli > r.CPUReq {
				r.Notes = append(r.Notes, "CPU above request")
			}
			if r.MemLimit == 0 && r.CPULimit == 0 {
				r.Notes = append(r.Notes, "no limits set")
			}
			out.TotalCPU += r.CPUMilli
			out.TotalMem += r.MemBytes
			out.Rows = append(out.Rows, r)
		}
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		if out.Rows[i].MemBytes != out.Rows[j].MemBytes {
			return out.Rows[i].MemBytes > out.Rows[j].MemBytes
		}
		return out.Rows[i].Pod < out.Rows[j].Pod
	})
	return out, nil
}

func orZero(s string) string {
	if strings.TrimSpace(s) == "" {
		return "0"
	}
	return s
}

// clusterMetrics reads metrics.k8s.io (GET only).
func (in *Inspector) clusterMetrics(ctx context.Context, ns string) ([]PodMetrics, error) {
	rc := in.cs.Discovery().RESTClient()
	if rc == nil {
		return nil, apierrors.NewNotFound(corev1.Resource("metrics"), "metrics.k8s.io")
	}
	raw, err := rc.Get().SetHeader("Accept", "application/json").AbsPath("/apis/metrics.k8s.io/v1beta1/namespaces/" + ns + "/pods").DoRaw(ctx)
	if err != nil {
		return nil, err
	}
	var body struct {
		Items []struct {
			Metadata   struct{ Name string } `json:"metadata"`
			Containers []struct {
				Name  string `json:"name"`
				Usage struct {
					CPU    string `json:"cpu"`
					Memory string `json:"memory"`
				} `json:"usage"`
			} `json:"containers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	out := make([]PodMetrics, 0, len(body.Items))
	for _, it := range body.Items {
		pm := PodMetrics{Name: it.Metadata.Name}
		for _, c := range it.Containers {
			pm.Containers = append(pm.Containers, ContainerMetrics{Name: c.Name, CPU: c.Usage.CPU, Memory: c.Usage.Memory})
		}
		out = append(out, pm)
	}
	return out, nil
}
