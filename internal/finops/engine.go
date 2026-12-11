package finops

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
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// Options configure a run.
type Options struct {
	Settings Settings
	Prices   *PriceBook
	// Usage overrides where usage comes from (tests).
	Usage UsageSource
	// AWS reads live AWS prices; nil uses the built-in table. AWSNote says
	// why it is nil (no sign-in for this cluster) so the page can tell.
	AWS     AWSPriceSource
	AWSNote string
}

const gib = 1 << 30

// Disclaimer is shown wherever a cost appears.
const Disclaimer = "Estimates from public list prices and what the cluster requests and uses. They are not your cloud bill: discounts, taxes, data transfer, NAT, node root volumes, snapshots and other services are not included."

// podRec is one pod that holds capacity on a node.
type podRec struct {
	key      string
	pod      *corev1.Pod
	node     string
	wl       string // workload key
	cpuReq   float64
	memReq   float64
	cpuEff   float64
	memEff   float64
	use      PodUsage
	hasUse   bool
	alloc    float64
	used     float64
	daemon   bool
	ready    bool
	oom      bool
	restarts int32
	pvcs     []string
	hostPath bool
}

type wlRec struct {
	WorkloadCost
	key       string
	pods      []*podRec
	specRepl  int
	hasUse    bool
	cpuP95Max float64
	memP95Max float64
	healthy   bool
	oom       bool
	pvcs      bool
}

type nodeRec struct {
	NodeCost
	node               *corev1.Node
	pods               []*podRec
	frac               float64
	allocCPU, allocMem float64
	unit               string
}

// run holds one analysis.
type run struct {
	ctx    context.Context
	liveOK bool
	in     *inspect.Inspector
	o      Options
	rep    *Report
	now    time.Time

	nodes           []*nodeRec
	nodeByName      map[string]*nodeRec
	pools           map[string]*Pool
	pods            []*podRec
	wls             map[string]*wlRec
	pvcMount        map[string]*podRec // ns/pvc -> a pod that mounts it
	scs             map[string]*storagev1.StorageClass
	cpuCore, memGiB float64 // blended $/month
	usage           *Usage
	notes           []string
	notesMu         sync.Mutex
}

// Run estimates the cost of the cluster behind in and finds ways to lower
// it. It only reads.
func Run(ctx context.Context, in *inspect.Inspector, o Options) (*Report, error) {
	if o.Prices == nil {
		o.Prices = DefaultPriceBook()
	}
	o.Settings = o.Settings.Normalised()
	r := &run{ctx: ctx, in: in, o: o, now: time.Now().UTC(), wls: map[string]*wlRec{}, nodeByName: map[string]*nodeRec{}, pvcMount: map[string]*podRec{}, scs: map[string]*storagev1.StorageClass{}}
	r.rep = &Report{
		Context: in.ContextName(), GeneratedAt: r.now, Currency: "USD", Settings: o.Settings,
		Namespaces: []NamespaceCost{}, Workloads: []WorkloadCost{}, Nodes: []NodeCost{}, Pools: []Pool{}, Volumes: []VolumeCost{},
		LoadBalancers: []LoadBalancerAlias{}, Opportunities: []Opportunity{}, Notes: []string{},
	}
	cs := in.Clientset()

	nl, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	pl, err := cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods: %w", err)
	}
	// The rest is best effort: a missing permission only removes detail.
	var (
		pvcs    []corev1.PersistentVolumeClaim
		svcs    []corev1.Service
		slices  []discoveryv1.EndpointSlice
		rss     []appsv1.ReplicaSet
		jobs    []batchv1.Job
		deps    []appsv1.Deployment
		sts     []appsv1.StatefulSet
		dss     []appsv1.DaemonSet
		wg      sync.WaitGroup
		mu      sync.Mutex
		skipped []string
	)
	try := func(what string, f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				mu.Lock()
				skipped = append(skipped, what)
				mu.Unlock()
			}
		}()
	}
	try("PersistentVolumeClaims", func() error {
		l, e := cs.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
		if e == nil {
			pvcs = l.Items
		}
		return e
	})
	try("Services", func() error {
		l, e := cs.CoreV1().Services("").List(ctx, metav1.ListOptions{})
		if e == nil {
			svcs = l.Items
		}
		return e
	})
	try("EndpointSlices", func() error {
		l, e := cs.DiscoveryV1().EndpointSlices("").List(ctx, metav1.ListOptions{})
		if e == nil {
			slices = l.Items
		}
		return e
	})
	try("ReplicaSets", func() error {
		l, e := cs.AppsV1().ReplicaSets("").List(ctx, metav1.ListOptions{})
		if e == nil {
			rss = l.Items
		}
		return e
	})
	try("Jobs", func() error {
		l, e := cs.BatchV1().Jobs("").List(ctx, metav1.ListOptions{})
		if e == nil {
			jobs = l.Items
		}
		return e
	})
	try("Deployments", func() error {
		l, e := cs.AppsV1().Deployments("").List(ctx, metav1.ListOptions{})
		if e == nil {
			deps = l.Items
		}
		return e
	})
	try("StatefulSets", func() error {
		l, e := cs.AppsV1().StatefulSets("").List(ctx, metav1.ListOptions{})
		if e == nil {
			sts = l.Items
		}
		return e
	})
	try("DaemonSets", func() error {
		l, e := cs.AppsV1().DaemonSets("").List(ctx, metav1.ListOptions{})
		if e == nil {
			dss = l.Items
		}
		return e
	})
	try("StorageClasses", func() error {
		l, e := cs.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
		if e == nil {
			for i := range l.Items {
				r.scs[l.Items[i].Name] = &l.Items[i]
			}
		}
		return e
	})
	wg.Wait()
	sort.Strings(skipped)

	// Usage runs while the objects are indexed.
	nsSet := map[string]bool{}
	for i := range pl.Items {
		nsSet[pl.Items[i].Namespace] = true
	}
	var nss []string
	for ns := range nsSet {
		nss = append(nss, ns)
	}
	sort.Strings(nss)
	// Usage (Prometheus) and live prices are network calls that do not
	// depend on each other, so they run side by side.
	var pwg sync.WaitGroup
	pwg.Add(1)
	go func() { defer pwg.Done(); r.fetchUsage(ctx, nss) }()
	r.priceNodes(ctx, nl.Items)
	pwg.Wait()
	r.indexPods(pl.Items, rss, jobs, deps, sts, dss)
	r.allocate()
	r.loadPools(ctx)
	vols := r.volumes(pvcs)
	lbs := r.loadBalancers(svcs, slices)
	r.finish(vols, lbs, skipped)
	r.opportunities()
	r.rollup()
	return r.rep, nil
}

// LoadBalancerAlias keeps the report's field type in one place.
type LoadBalancerAlias = LBCost

func (r *run) note(s string) {
	r.notesMu.Lock()
	r.notes = append(r.notes, s)
	r.notesMu.Unlock()
}

func (r *run) fetchUsage(ctx context.Context, namespaces []string) {
	r.rep.Usage = UsageInfo{Source: "none", Confidence: "None"}
	srcs := []UsageSource{r.o.Usage}
	if r.o.Usage == nil {
		srcs = sourceFor(r.in, namespaces)
	}
	// Every source is asked at once and the best answer (first in the list)
	// wins, so a slow or dead Prometheus does not add its timeout to the
	// metrics-server fallback.
	type answer struct {
		u   *Usage
		err error
	}
	answers := make([]answer, len(srcs))
	var swg sync.WaitGroup
	for i, s := range srcs {
		swg.Add(1)
		go func() {
			defer swg.Done()
			c, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			answers[i].u, answers[i].err = s.Usage(c)
		}()
	}
	swg.Wait()
	var reasons []string
	for _, a := range answers {
		u, err := a.u, a.err
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		r.usage = u
		r.rep.Usage = UsageInfo{Available: true, Source: u.Source, Confidence: u.Confidence}
		if u.Window > 0 {
			r.rep.Usage.Window = fmt.Sprintf("last %d hours", int(u.Window.Hours()))
		} else {
			r.rep.Usage.Window = "one reading now"
		}
		if u.Source == "metrics-server" {
			r.note("No Prometheus answered, so usage is a single metrics-server reading. Right-sizing and idle detection are limited; connect Prometheus for 24-hour percentiles.")
		}
		return
	}
	r.rep.Usage.Reason = "Neither Prometheus nor metrics-server returned usage"
	if len(reasons) > 0 {
		r.rep.Usage.Reason += " (" + truncate(reasons[len(reasons)-1], 120) + ")"
	}
	r.note("Usage is unknown, so costs are shown by what pods request. Used/idle split, right-sizing and idle detection need Prometheus or metrics-server.")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// ---- nodes ---------------------------------------------------------------

func label(n *corev1.Node, keys ...string) string {
	for _, k := range keys {
		if v := n.Labels[k]; v != "" {
			return v
		}
	}
	return ""
}

func detectProvider(nodes []corev1.Node) string {
	for i := range nodes {
		n := &nodes[i]
		switch {
		case strings.HasPrefix(n.Spec.ProviderID, "aws:"):
			return "aws"
		case strings.HasPrefix(n.Spec.ProviderID, "azure:"):
			return "azure"
		}
		for k := range n.Labels {
			switch {
			case strings.HasPrefix(k, "eks.amazonaws.com/"):
				return "aws"
			case strings.HasPrefix(k, "kubernetes.azure.com/"):
				return "azure"
			}
		}
	}
	return "unknown"
}

type pk struct {
	region, typ string
	spot        bool
}

type liveResult struct {
	prices map[pk]Price
	err    error
}

// liveAWSPrices asks the Price List API for every distinct instance type at
// once (a few at a time), instead of one after another. The first failure
// stops the rest and the built-in table covers what is missing.
func (r *run) liveAWSPrices(ctx context.Context, prov string, nodes []corev1.Node) liveResult {
	res := liveResult{prices: map[pk]Price{}}
	if prov != "aws" || r.o.AWS == nil {
		return res
	}
	want := map[pk]bool{}
	for i := range nodes {
		n := &nodes[i]
		if _, ok := r.o.Settings.PriceOverrides[label(n, "node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type")]; ok {
			continue
		}
		typ := label(n, "node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type")
		reg := label(n, "topology.kubernetes.io/region", "failure-domain.beta.kubernetes.io/region")
		if reg == "" {
			if z := label(n, "topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone"); len(z) > 1 {
				reg = z[:len(z)-1]
			}
		}
		if typ == "" || reg == "" {
			continue
		}
		spot := strings.EqualFold(n.Labels["eks.amazonaws.com/capacityType"], "SPOT") ||
			strings.EqualFold(n.Labels["karpenter.sh/capacity-type"], "spot")
		want[pk{reg, typ, spot}] = true
	}
	keys := make([]pk, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.region != b.region {
			return a.region < b.region
		}
		if a.typ != b.typ {
			return a.typ < b.typ
		}
		return !a.spot && b.spot
	})
	// The first lookup goes alone: if the credentials or permissions are
	// wrong, one call fails instead of several at once.
	if len(keys) > 0 {
		lc, cancel := context.WithTimeout(ctx, 20*time.Second)
		lp, err := r.o.Prices.LiveAWS(lc, r.o.AWS, keys[0].region, keys[0].typ, keys[0].spot)
		cancel()
		if err != nil {
			res.err = err
			return res
		}
		res.prices[keys[0]] = lp
		keys = keys[1:]
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			mu.Lock()
			failed := res.err != nil
			mu.Unlock()
			if failed {
				return
			}
			lc, cancel := context.WithTimeout(ctx, 20*time.Second)
			lp, err := r.o.Prices.LiveAWS(lc, r.o.AWS, k.region, k.typ, k.spot)
			cancel()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if res.err == nil {
					res.err = err
				}
				return
			}
			res.prices[k] = lp
		}()
	}
	wg.Wait()
	return res
}

func (r *run) priceNodes(ctx context.Context, nodes []corev1.Node) {
	prov := detectProvider(nodes)
	r.rep.Provider = prov
	regions := map[string]int{}
	for i := range nodes {
		n := &nodes[i]
		reg := label(n, "topology.kubernetes.io/region", "failure-domain.beta.kubernetes.io/region")
		if reg == "" && prov == "aws" {
			if z := label(n, "topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone"); len(z) > 1 {
				reg = z[:len(z)-1]
			}
		}
		regions[reg]++
	}
	best := ""
	for reg, c := range regions {
		if c > regions[best] || (c == regions[best] && reg < best) {
			best = reg
		}
	}
	r.rep.Region = best

	spotDisc := r.o.Settings.SpotDiscountPercent / 100
	if spotDisc == 0 {
		spotDisc = 0.65
		if prov == "azure" {
			spotDisc = 0.70
		}
	}
	disc := r.o.Settings.DiscountPercent / 100
	cache := map[pk]Price{}
	sources := map[string]bool{}
	var liveErr error
	defer func() {
		switch {
		case liveErr != nil:
			r.note("Live AWS prices were not available (" + truncate(liveErr.Error(), 140) + "), so the built-in price table was used for the rest. It needs pricing:GetProducts and ec2:DescribeSpotPriceHistory.")
		case prov == "aws" && r.o.AWS == nil && r.o.AWSNote != "":
			r.note(r.o.AWSNote + " AWS prices come from the built-in table.")
		}
	}()

	live := r.liveAWSPrices(ctx, prov, nodes)
	if live.err != nil {
		liveErr = live.err
	}
	for i := range nodes {
		n := &nodes[i]
		nr := &nodeRec{node: n}
		nr.Name = n.Name
		nr.InstanceType = label(n, "node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type")
		nr.Arch = label(n, "kubernetes.io/arch", "beta.kubernetes.io/arch")
		nr.Zone = label(n, "topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone")
		nr.Role = "worker"
		if _, ok := n.Labels["node-role.kubernetes.io/control-plane"]; ok {
			nr.Role = "control-plane"
		} else if _, ok := n.Labels["node-role.kubernetes.io/master"]; ok {
			nr.Role = "control-plane"
		}
		nr.Spot = strings.EqualFold(n.Labels["eks.amazonaws.com/capacityType"], "SPOT") ||
			strings.EqualFold(n.Labels["karpenter.sh/capacity-type"], "spot") ||
			strings.EqualFold(n.Labels["kubernetes.azure.com/scalesetpriority"], "spot")
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady {
				nr.Ready = c.Status == corev1.ConditionTrue
			}
		}
		nr.Group = label(n, "eks.amazonaws.com/nodegroup", "karpenter.sh/nodepool", "karpenter.sh/provisioner-name", "kubernetes.azure.com/agentpool", "agentpool", "alpha.eksctl.io/nodegroup-name")
		nr.Provisioner = ProvOther
		if pv, g := provisionerOf(n.Labels); g != "" {
			nr.Provisioner = pv
			nr.Group = g
		}
		if nr.Group == "" {
			nr.Group = nr.InstanceType
			if nr.Group == "" {
				nr.Group = "nodes"
			}
		}
		if nr.Role == "control-plane" {
			nr.Group = "control-plane"
		}
		a := n.Status.Allocatable
		if len(a) == 0 {
			a = n.Status.Capacity
		}
		nr.allocCPU = float64(a.Cpu().MilliValue()) / 1000
		nr.allocMem = float64(a.Memory().Value())
		nr.CPUAllocatable, nr.MemAllocatable = nr.allocCPU, nr.allocMem/gib
		capCPU := float64(n.Status.Capacity.Cpu().MilliValue()) / 1000
		capMem := float64(n.Status.Capacity.Memory().Value()) / gib
		if capCPU == 0 {
			capCPU, capMem = nr.allocCPU, nr.MemAllocatable
		}

		reg := label(n, "topology.kubernetes.io/region", "failure-domain.beta.kubernetes.io/region")
		if reg == "" {
			reg = r.rep.Region
		}
		var p Price
		if ov, ok := r.o.Settings.PriceOverrides[nr.InstanceType]; ok && ov > 0 {
			p = Price{List: ov, Source: "your price override for " + nr.InstanceType}
		} else if cp, ok := cache[pk{reg, nr.InstanceType, nr.Spot}]; ok {
			p = cp
		} else {
			if lp, ok := live.prices[pk{reg, nr.InstanceType, nr.Spot}]; ok {
				p = lp
				r.liveOK = true
			}
			if p.List == 0 {
				p = r.o.Prices.Lookup(ctx, prov, reg, nr.InstanceType, capCPU, capMem)
			}
			cache[pk{reg, nr.InstanceType, nr.Spot}] = p
		}
		nr.ListHourly, nr.PriceSource, nr.Estimated = p.List, p.Source, p.Guessed
		hour := p.List * (1 - disc)
		if nr.Spot {
			if p.Spot > 0 {
				hour = p.Spot
				nr.PriceSource = fmt.Sprintf("live %s Spot price; On-Demand list $%.4f/h", strings.ToUpper(prov[:1])+prov[1:], p.List)
			} else {
				hour = p.List * (1 - spotDisc)
				nr.PriceSource = fmt.Sprintf("%s, Spot estimated at %.0f%% below On-Demand", p.Source, spotDisc*100)
				nr.Estimated = true
			}
		}
		nr.HourlyPrice = hour
		nr.Monthly = hour * HoursPerMonth
		sources[nr.PriceSource] = true
		nr.Flags = []string{}
		r.nodes = append(r.nodes, nr)
		r.nodeByName[nr.Name] = nr
	}
	for s := range sources {
		r.rep.Pricing.Sources = append(r.rep.Pricing.Sources, s)
	}
	sort.Strings(r.rep.Pricing.Sources)
	r.rep.Pricing.Disclaimer = Disclaimer
	if disc > 0 {
		r.rep.Pricing.Sources = append(r.rep.Pricing.Sources, fmt.Sprintf("Your discount of %.0f%% is taken off On-Demand node prices", r.o.Settings.DiscountPercent))
	}
	if r.rep.Region == "" {
		r.note("The nodes carry no region label, so regional price differences are not applied.")
	}
}

// ---- pods and workloads ----------------------------------------------------

func podRequests(p *corev1.Pod) (cpu, mem float64) {
	for _, c := range p.Spec.Containers {
		cpu += float64(c.Resources.Requests.Cpu().MilliValue()) / 1000
		mem += float64(c.Resources.Requests.Memory().Value())
	}
	return
}

func controllerOf(refs []metav1.OwnerReference) *metav1.OwnerReference {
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

func (r *run) indexPods(pods []corev1.Pod, rss []appsv1.ReplicaSet, jobs []batchv1.Job, deps []appsv1.Deployment, sts []appsv1.StatefulSet, dss []appsv1.DaemonSet) {
	rsOwner := map[string]*metav1.OwnerReference{}
	for i := range rss {
		rsOwner[rss[i].Namespace+"/"+rss[i].Name] = controllerOf(rss[i].OwnerReferences)
	}
	jobOwner := map[string]*metav1.OwnerReference{}
	for i := range jobs {
		jobOwner[jobs[i].Namespace+"/"+jobs[i].Name] = controllerOf(jobs[i].OwnerReferences)
	}
	repl := map[string]int{}
	for i := range deps {
		n := 1
		if deps[i].Spec.Replicas != nil {
			n = int(*deps[i].Spec.Replicas)
		}
		repl["Deployment/"+deps[i].Namespace+"/"+deps[i].Name] = n
	}
	for i := range sts {
		n := 1
		if sts[i].Spec.Replicas != nil {
			n = int(*sts[i].Spec.Replicas)
		}
		repl["StatefulSet/"+sts[i].Namespace+"/"+sts[i].Name] = n
	}
	for i := range dss {
		repl["DaemonSet/"+dss[i].Namespace+"/"+dss[i].Name] = int(dss[i].Status.DesiredNumberScheduled)
	}

	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			// Unscheduled pods hold no node; finished pods still mounting a PVC are indexed below.
			r.indexMounts(p, nil)
			continue
		}
		nr := r.nodeByName[p.Spec.NodeName]
		if nr == nil {
			continue
		}
		rec := &podRec{key: p.Namespace + "/" + p.Name, pod: p, node: nr.Name}
		rec.cpuReq, rec.memReq = podRequests(p)
		if u, ok := r.usage.pod(rec.key); ok {
			rec.use, rec.hasUse = u, true
		}
		rec.cpuEff, rec.memEff = rec.cpuReq, rec.memReq
		if rec.hasUse {
			if rec.use.CPUAvg > rec.cpuEff {
				rec.cpuEff = rec.use.CPUAvg
			}
			if rec.use.MemAvg > rec.memEff {
				rec.memEff = rec.use.MemAvg
			}
		}
		rec.ready = p.Status.Phase == corev1.PodRunning
		for _, cs := range p.Status.ContainerStatuses {
			if !cs.Ready {
				rec.ready = false
			}
			rec.restarts += cs.RestartCount
			if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
				rec.oom = true
			}
			if w := cs.State.Waiting; w != nil {
				rec.ready = false
			}
		}
		r.indexMounts(p, rec)

		// Workload.
		kind, name := "Pod", p.Name
		if c := controllerOf(p.OwnerReferences); c != nil {
			kind, name = c.Kind, c.Name
			switch c.Kind {
			case "ReplicaSet":
				if o := rsOwner[p.Namespace+"/"+c.Name]; o != nil {
					kind, name = o.Kind, o.Name
				}
			case "Job":
				if o := jobOwner[p.Namespace+"/"+c.Name]; o != nil {
					kind, name = o.Kind, o.Name
				}
			}
		}
		rec.daemon = kind == "DaemonSet"
		key := kind + "/" + p.Namespace + "/" + name
		rec.wl = key
		w := r.wls[key]
		if w == nil {
			w = &wlRec{key: key, specRepl: repl[key], healthy: true}
			w.Kind, w.Namespace, w.Name = kind, p.Namespace, name
			r.wls[key] = w
		}
		w.pods = append(w.pods, rec)
		nr.pods = append(nr.pods, rec)
		r.pods = append(r.pods, rec)
	}
}

func (u *Usage) pod(key string) (PodUsage, bool) {
	if u == nil {
		return PodUsage{}, false
	}
	p, ok := u.Pods[key]
	return p, ok
}

func (r *run) indexMounts(p *corev1.Pod, rec *podRec) {
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			k := p.Namespace + "/" + v.PersistentVolumeClaim.ClaimName
			if rec != nil {
				rec.pvcs = append(rec.pvcs, k)
			}
			if r.pvcMount[k] == nil {
				if rec == nil {
					rec = &podRec{key: p.Namespace + "/" + p.Name, pod: p}
				}
				r.pvcMount[k] = rec
			}
		}
		if v.HostPath != nil && rec != nil {
			rec.hostPath = true
		}
	}
}

// ---- allocation -------------------------------------------------------------

func frac(c, m, allocC, allocM float64) float64 {
	var f float64
	if allocC > 0 {
		f += 0.5 * c / allocC
	}
	if allocM > 0 {
		f += 0.5 * m / allocM
	}
	return f
}

func min64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func (r *run) allocate() {
	known := r.usage != nil
	for _, nr := range r.nodes {
		var sum float64
		for _, p := range nr.pods {
			sum += frac(p.cpuEff, p.memEff, nr.allocCPU, nr.allocMem)
		}
		scale := 1.0
		if sum > 1 {
			scale = 1 / sum
		}
		var alloc, used, reqC, reqM, useC, useM float64
		for _, p := range nr.pods {
			p.alloc = frac(p.cpuEff, p.memEff, nr.allocCPU, nr.allocMem) * scale * nr.Monthly
			if known && p.hasUse {
				p.used = frac(min64(p.use.CPUAvg, p.cpuEff), min64(p.use.MemAvg, p.memEff), nr.allocCPU, nr.allocMem) * scale * nr.Monthly
			} else {
				p.used = p.alloc
			}
			alloc += p.alloc
			used += p.used
			reqC += p.cpuReq
			reqM += p.memReq
			useC += p.use.CPUAvg
			useM += p.use.MemAvg
		}
		nr.Pods = len(nr.pods)
		nr.Used, nr.RequestedIdle = used, alloc-used
		nr.Unallocated = nr.Monthly - alloc
		if nr.Unallocated < 0 {
			nr.Unallocated = 0
		}
		nr.CPURequested, nr.MemRequested = reqC, reqM/gib
		nr.CPUUsed, nr.MemUsed = useC, useM/gib
		pc, pm := 0.0, 0.0
		if nr.allocCPU > 0 {
			pc = reqC / nr.allocCPU
		}
		if nr.allocMem > 0 {
			pm = reqM / nr.allocMem
		}
		if pm > pc {
			pc = pm
		}
		nr.PackingPct = pc * 100
		if !nr.Ready {
			nr.Flags = append(nr.Flags, "Not ready")
		}
		if nr.Spot {
			nr.Flags = append(nr.Flags, "Spot")
		}
		if nr.Role == "worker" && nr.Ready {
			nonDS := 0
			for _, p := range nr.pods {
				if !p.daemon {
					nonDS++
				}
			}
			switch {
			case nonDS == 0:
				nr.Flags = append(nr.Flags, "Empty")
			case nr.PackingPct < 30:
				nr.Flags = append(nr.Flags, "Low packing")
			}
		}
	}
	// Blended unit costs from the worker nodes.
	var cost, cpu, mem float64
	for _, nr := range r.nodes {
		if nr.Role == "worker" {
			cost += nr.Monthly
			cpu += nr.allocCPU
			mem += nr.allocMem / gib
		}
	}
	if cpu > 0 {
		r.cpuCore = 0.5 * cost / cpu
	}
	if mem > 0 {
		r.memGiB = 0.5 * cost / mem
	}

	// Workload rollups.
	for _, w := range r.wls {
		w.Replicas = len(w.pods)
		var reqC, reqM, useC, useM float64
		for _, p := range w.pods {
			w.Compute += p.alloc
			w.Used += p.used
			reqC += p.cpuReq
			reqM += p.memReq
			if p.hasUse {
				w.hasUse = true
				useC += p.use.CPUAvg
				useM += p.use.MemAvg
				w.CPUP95 += p.use.CPUP95
				w.MemP95 += p.use.MemP95 / gib
				if p.use.CPUP95 > w.cpuP95Max {
					w.cpuP95Max = p.use.CPUP95
				}
				if p.use.MemP95 > w.memP95Max {
					w.memP95Max = p.use.MemP95
				}
			}
			if !p.ready || p.restarts > 5 {
				w.healthy = false
			}
			if p.oom {
				w.oom = true
			}
			if len(p.pvcs) > 0 {
				w.pvcs = true
			}
		}
		w.RequestedIdle = w.Compute - w.Used
		w.CPURequested, w.MemRequested = reqC, reqM/gib
		w.CPUUsed, w.MemUsed = useC, useM/gib
		w.NoRequests = reqC == 0 && reqM == 0
		w.Efficiency = -1
		if known && w.Compute > 0 {
			w.Efficiency = 100 * w.Used / w.Compute
		}
	}
}

// ---- storage and load balancers --------------------------------------------

// storagePrice is $/GiB-month for a volume.
func (r *run) storagePrice(class string) (float64, string) {
	sc := r.scs[class]
	prov := r.rep.Provider
	typ := ""
	if sc != nil {
		typ = strings.ToLower(sc.Parameters["type"] + sc.Parameters["skuName"] + sc.Parameters["storageaccounttype"])
		switch {
		case strings.Contains(sc.Provisioner, "efs"):
			return 0.30, "EFS standard"
		case strings.Contains(sc.Provisioner, "file."):
			return 0.06, "Azure Files"
		}
	}
	if typ == "" {
		typ = strings.ToLower(class)
	}
	switch prov {
	case "azure":
		switch {
		case strings.Contains(typ, "standardssd"):
			return 0.075, "Standard SSD"
		case strings.Contains(typ, "standard_lrs") || strings.Contains(typ, "hdd"):
			return 0.046, "Standard HDD"
		}
		return 0.154, "Premium SSD"
	default:
		switch {
		case strings.Contains(typ, "gp2"):
			return 0.10, "EBS gp2"
		case strings.Contains(typ, "io1"), strings.Contains(typ, "io2"):
			return 0.125, "EBS io"
		case strings.Contains(typ, "st1"):
			return 0.045, "EBS st1"
		case strings.Contains(typ, "sc1"):
			return 0.015, "EBS sc1"
		}
		return 0.08, "EBS gp3"
	}
}

func (r *run) volumes(pvcs []corev1.PersistentVolumeClaim) []VolumeCost {
	out := []VolumeCost{}
	for i := range pvcs {
		c := &pvcs[i]
		if c.Status.Phase == corev1.ClaimPending || c.Status.Phase == corev1.ClaimLost {
			continue // nothing is provisioned yet, or it is gone
		}
		size := c.Status.Capacity.Storage()
		if size.IsZero() {
			size = c.Spec.Resources.Requests.Storage()
		}
		class := ""
		if c.Spec.StorageClassName != nil {
			class = *c.Spec.StorageClassName
		}
		price, _ := r.storagePrice(class)
		v := VolumeCost{Namespace: c.Namespace, Name: c.Name, StorageClass: class, SizeGiB: float64(size.Value()) / gib}
		v.Monthly = v.SizeGiB * price
		if m := r.pvcMount[c.Namespace+"/"+c.Name]; m != nil {
			v.UsedBy = m.pod.Name
			if m.wl != "" {
				if w := r.wls[m.wl]; w != nil {
					w.Storage += v.Monthly
				}
			}
		} else {
			v.Unused = true
		}
		out = append(out, v)
	}
	return out
}

func (r *run) loadBalancers(svcs []corev1.Service, slices []discoveryv1.EndpointSlice) []LBCost {
	out := []LBCost{}
	ready := map[string]int{}
	haveSlices := len(slices) > 0
	for i := range slices {
		s := &slices[i]
		svc := s.Labels["kubernetes.io/service-name"]
		for _, e := range s.Endpoints {
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				ready[s.Namespace+"/"+svc] += len(e.Addresses)
			}
		}
	}
	per := 0.0
	switch r.rep.Provider {
	case "aws":
		per = 0.0225 * HoursPerMonth
	case "azure":
		per = 0.025 * HoursPerMonth
	}
	for i := range svcs {
		s := &svcs[i]
		if s.Spec.Type != corev1.ServiceTypeLoadBalancer {
			continue
		}
		n := ready[s.Namespace+"/"+s.Name]
		out = append(out, LBCost{Namespace: s.Namespace, Name: s.Name, Monthly: per, Endpoints: n, Unused: haveSlices && n == 0})
	}
	if len(out) > 0 && per == 0 {
		r.note("Load balancer prices are only known for AWS and Azure; they are shown as $0 here.")
	}
	return out
}

// ---- report ---------------------------------------------------------------

func (r *run) finish(vols []VolumeCost, lbs []LBCost, skipped []string) {
	rep := r.rep
	rep.Volumes, rep.LoadBalancers = vols, lbs
	s := &rep.Summary
	s.UsageKnown = r.usage != nil
	for _, nr := range r.nodes {
		rep.Nodes = append(rep.Nodes, nr.NodeCost)
		s.Nodes++
		if nr.Role == "control-plane" {
			// Self-managed control-plane nodes are a fixed cost, not capacity
			// to optimise.
			s.ControlPlane += nr.Monthly
			continue
		}
		s.Compute += nr.Monthly
		s.Used += nr.Used
		s.RequestedIdle += nr.RequestedIdle
		s.Unallocated += nr.Unallocated
		if nr.Spot {
			s.SpotNodes++
		}
		s.CPUAllocatable += nr.CPUAllocatable
		s.MemAllocatable += nr.MemAllocatable
		s.CPURequested += nr.CPURequested
		s.MemRequested += nr.MemRequested
		s.CPUUsed += nr.CPUUsed
		s.MemUsed += nr.MemUsed
	}
	for _, v := range vols {
		s.Storage += v.Monthly
	}
	for _, l := range lbs {
		s.LoadBalancer += l.Monthly
	}
	if strings.Contains(r.versionString(), "-eks-") {
		s.ControlPlane += 0.10 * HoursPerMonth
		r.note("The EKS control plane ($0.10 per hour) is included in the cluster total.")
	}
	s.Total = s.Compute + s.Storage + s.LoadBalancer + s.ControlPlane
	for _, w := range r.wls {
		w.Total = w.Compute + w.Storage
	}
	if len(skipped) > 0 {
		r.note("Kurix may not read " + strings.Join(skipped, ", ") + " with these credentials; the costs that depend on them are left out.")
	}
	r.note("Node cost is shared between pods by what they request (half by CPU, half by memory); capacity nobody requested is shown as unallocated, not charged to a namespace.")
}

func (r *run) versionString() string {
	if v, err := r.in.Clientset().Discovery().ServerVersion(); err == nil && v != nil {
		return v.GitVersion
	}
	return ""
}

func (r *run) rollup() {
	rep := r.rep
	byNS := map[string]*NamespaceCost{}
	get := func(ns string) *NamespaceCost {
		if n := byNS[ns]; n != nil {
			return n
		}
		n := &NamespaceCost{Name: ns, Efficiency: -1}
		byNS[ns] = n
		return n
	}
	for _, w := range r.wls {
		n := get(w.Namespace)
		n.Compute += w.Compute
		n.Used += w.Used
		n.RequestedIdle += w.RequestedIdle
		n.Pods += w.Replicas
		n.Workloads++
		n.CPURequested += w.CPURequested
		n.CPUUsed += w.CPUUsed
		n.MemRequested += w.MemRequested
		n.MemUsed += w.MemUsed
	}
	for _, v := range rep.Volumes {
		get(v.Namespace).Storage += v.Monthly
	}
	for _, l := range rep.LoadBalancers {
		get(l.Namespace).LoadBalancer += l.Monthly
	}
	for _, o := range rep.Opportunities {
		if o.Namespace != "" {
			get(o.Namespace).Savings += o.MonthlySavings
		}
	}
	for _, w := range r.wls {
		for _, o := range rep.Opportunities {
			if o.Resource.Namespace == w.Namespace && o.Resource.Name == w.Name && o.Resource.Kind == w.Kind {
				w.Savings += o.MonthlySavings
			}
		}
		rep.Workloads = append(rep.Workloads, w.WorkloadCost)
	}
	for _, n := range byNS {
		n.Total = n.Compute + n.Storage + n.LoadBalancer
		if rep.Summary.UsageKnown && n.Compute > 0 {
			n.Efficiency = 100 * n.Used / n.Compute
		}
		if rep.Summary.Total > 0 {
			n.SharePct = 100 * n.Total / rep.Summary.Total
		}
		rep.Namespaces = append(rep.Namespaces, *n)
	}
	sort.Slice(rep.Namespaces, func(i, j int) bool {
		if rep.Namespaces[i].Total != rep.Namespaces[j].Total {
			return rep.Namespaces[i].Total > rep.Namespaces[j].Total
		}
		return rep.Namespaces[i].Name < rep.Namespaces[j].Name
	})
	sort.Slice(rep.Workloads, func(i, j int) bool {
		if rep.Workloads[i].Total != rep.Workloads[j].Total {
			return rep.Workloads[i].Total > rep.Workloads[j].Total
		}
		return rep.Workloads[i].Name < rep.Workloads[j].Name
	})
	sort.Slice(rep.Nodes, func(i, j int) bool {
		if rep.Nodes[i].Monthly != rep.Nodes[j].Monthly {
			return rep.Nodes[i].Monthly > rep.Nodes[j].Monthly
		}
		return rep.Nodes[i].Name < rep.Nodes[j].Name
	})
	rep.Notes = append(rep.Notes, r.notes...)
	// Node rows were copied before opportunities; keep them in step.
}

// regionOf is the region a node's price was looked up in.
func (r *run) regionOf(nr *nodeRec) string {
	if v := label(nr.node, "topology.kubernetes.io/region", "failure-domain.beta.kubernetes.io/region"); v != "" {
		return v
	}
	return r.rep.Region
}
