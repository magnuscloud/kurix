package finops

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Thresholds. They are deliberately plain so each recommendation can be
// explained in a sentence.
const (
	cpuHeadroom   = 1.20 // recommended CPU request = p95 usage × 1.2
	memHeadroom   = 1.30 // recommended memory request = p95 usage × 1.3
	minShrinkPct  = 25.0 // only suggest when a request is at least this far above need
	minSavings    = 1.0  // dollars per month, below which a finding is noise
	idleCPU       = 0.02 // cores: a workload whose total p95 CPU stays below this looks idle
	packTarget    = 0.80 // consolidation fills nodes to this share of requests
	minIdleWLCost = 2.0
)

func riskWeight(r string) float64 {
	switch r {
	case "Low":
		return 1
	case "Medium":
		return 1.6
	}
	return 2.5
}

func confWeight(c string) float64 {
	switch c {
	case "High":
		return 1
	case "Medium":
		return 0.8
	}
	return 0.6
}

func money(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("$%.0f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func cores(v float64) string {
	if v < 1 {
		return fmt.Sprintf("%dm", int(math.Round(v*1000)))
	}
	return fmt.Sprintf("%.2g", v)
}

func mib(b float64) string {
	m := b / (1 << 20)
	if m >= 1024 {
		return fmt.Sprintf("%.1fGi", m/1024)
	}
	return fmt.Sprintf("%dMi", int(math.Round(m)))
}

func isSystemNS(ns string) bool {
	return strings.HasPrefix(ns, "kube-") || strings.HasSuffix(ns, "-system")
}

func bump(risk string) string {
	switch risk {
	case "Low":
		return "Medium"
	case "Medium":
		return "High"
	}
	return risk
}

func (r *run) add(o Opportunity) {
	if o.MonthlySavings < minSavings {
		return
	}
	o.MonthlySavings = round2(o.MonthlySavings)
	if o.Evidence == nil {
		o.Evidence = []string{}
	}
	o.ID = fmt.Sprintf("%s:%s", o.Type, strings.ToLower(strings.ReplaceAll(o.Resource.String(), " ", "/")))
	o.Score = o.MonthlySavings / riskWeight(o.Risk) * confWeight(o.Confidence)
	r.rep.Opportunities = append(r.rep.Opportunities, o)
}

func (r *run) opportunities() {
	r.unused()
	r.workloadOpps()
	r.nodeOpps()

	rep := r.rep
	total := rep.Summary.Total
	for i := range rep.Opportunities {
		o := &rep.Opportunities[i]
		pct := 0.0
		if total > 0 {
			pct = 100 * o.Score / total
		}
		switch {
		case o.MonthlySavings < 5:
			o.Priority = "P3"
		case pct >= 3:
			o.Priority = "P1"
		case pct >= 1:
			o.Priority = "P2"
		default:
			o.Priority = "P3"
		}
	}
	sort.SliceStable(rep.Opportunities, func(i, j int) bool {
		a, b := rep.Opportunities[i], rep.Opportunities[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.ID < b.ID
	})
	var unused, idle, rs, cons float64
	for _, o := range rep.Opportunities {
		rep.Summary.SavingsTotal += o.MonthlySavings
		switch o.Type {
		case TypeUnusedPVC, TypeUnusedLB:
			unused += o.MonthlySavings
		case TypeIdle:
			idle += o.MonthlySavings
		case TypeRightsize:
			rs += o.MonthlySavings
		case TypeConsolidate:
			cons += o.MonthlySavings
		}
	}
	rep.Summary.SavingsConservative = unused + idle + math.Max(rs, cons)
	rep.Summary.Opportunities = len(rep.Opportunities)
	rep.Summary.SavingsTotal = round2(rep.Summary.SavingsTotal)
	rep.Summary.SavingsConservative = round2(rep.Summary.SavingsConservative)
	if len(rep.Opportunities) > 0 {
		r.notes = append(r.notes, "Opportunities overlap (right-sizing frees the capacity that consolidation removes), so the savings are not additive. The conservative figure counts unused resources, idle workloads and the larger of right-sizing and consolidation.")
	}
}

// unused finds volumes and load balancers nothing uses.
func (r *run) unused() {
	for _, v := range r.rep.Volumes {
		if !v.Unused {
			continue
		}
		r.add(Opportunity{
			Type: TypeUnusedPVC, Title: "Unused volume", Namespace: v.Namespace,
			Resource:       Resource{Kind: "PersistentVolumeClaim", Namespace: v.Namespace, Name: v.Name},
			MonthlySavings: v.Monthly, Risk: "Medium", Confidence: "High",
			Message: fmt.Sprintf("PVC %s/%s (%.0f GiB) is bound but no pod mounts it, and costs about %s a month.", v.Namespace, v.Name, v.SizeGiB, money(v.Monthly)),
			Evidence: []string{
				fmt.Sprintf("No pod in %s lists claimName %q under spec.volumes.", v.Namespace, v.Name),
				fmt.Sprintf("%.0f GiB on storage class %q at the provider's list price.", v.SizeGiB, v.StorageClass),
			},
			Action:  "Check whether the data is still needed, snapshot or back it up if so, then delete the claim. Deleting a PVC can delete its volume, depending on the reclaim policy.",
			Command: fmt.Sprintf("kubectl get pvc %s -n %s -o yaml", v.Name, v.Namespace),
			Caveats: []string{"A StatefulSet scaled to zero or a job that runs rarely may own this volume. Kurix only sees pods that exist now."},
		})
	}
	for _, l := range r.rep.LoadBalancers {
		if !l.Unused || l.Monthly == 0 {
			continue
		}
		r.add(Opportunity{
			Type: TypeUnusedLB, Title: "Load balancer with no backends", Namespace: l.Namespace,
			Resource:       Resource{Kind: "Service", Namespace: l.Namespace, Name: l.Name},
			MonthlySavings: l.Monthly, Risk: "Low", Confidence: "High",
			Message: fmt.Sprintf("Service %s/%s provisions a cloud load balancer (about %s a month) but has no ready endpoints.", l.Namespace, l.Name, money(l.Monthly)),
			Evidence: []string{
				"spec.type is LoadBalancer.",
				"Its EndpointSlices hold 0 ready addresses.",
				"The base hourly charge applies even when no traffic arrives; data processing charges are not included.",
			},
			Action:  "If nothing should receive traffic here, delete the Service (or change its type to ClusterIP). If the backing pods are failing, fix them first: see Root cause.",
			Command: fmt.Sprintf("kubectl get endpointslices -n %s -l kubernetes.io/service-name=%s", l.Namespace, l.Name),
		})
	}
}

func (r *run) workloadOpps() {
	wls := make([]*wlRec, 0, len(r.wls))
	for _, w := range r.wls {
		wls = append(wls, w)
	}
	sort.Slice(wls, func(i, j int) bool { return wls[i].key < wls[j].key })
	if r.usage == nil {
		return
	}
	conf := r.usage.Confidence
	for _, w := range wls {
		if isSystemNS(w.Namespace) || w.Kind == "DaemonSet" || w.Kind == "Pod" || w.Kind == "Job" || w.Kind == "CronJob" || !w.hasUse || !w.healthy {
			continue
		}
		res := Resource{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name}
		n := float64(len(w.pods))

		// Idle: near-zero CPU all day, for a workload that is otherwise healthy.
		if conf == "High" && w.CPUP95 < idleCPU && w.Compute >= minIdleWLCost {
			r.add(Opportunity{
				Type: TypeIdle, Title: "Idle workload", Namespace: w.Namespace, Resource: res,
				MonthlySavings: w.Compute, Risk: "Medium", Confidence: "Medium",
				Message: fmt.Sprintf("%s %s/%s has used almost no CPU for the last day (95th percentile %s across %d pods) but holds capacity worth %s a month.", w.Kind, w.Namespace, w.Name, cores(w.CPUP95), len(w.pods), money(w.Compute)),
				Evidence: []string{
					fmt.Sprintf("CPU: 95th percentile %s, average %s over %s, against %s requested.", cores(w.CPUP95), cores(w.CPUUsed), r.rep.Usage.Window, cores(w.CPURequested)),
					fmt.Sprintf("Memory: %s in use on average against %s requested.", mib(w.MemUsed*gib), mib(w.MemRequested*gib)),
					"All of its pods are Running and Ready, so this is not a failing workload.",
				},
				Action:  "Confirm the workload is unused (no traffic, no consumers), then scale it to zero or remove it. An event-driven service or a rarely used admin tool can look the same.",
				Command: fmt.Sprintf("kubectl scale %s/%s -n %s --replicas=0", strings.ToLower(w.Kind), w.Name, w.Namespace),
				Caveats: []string{"Kurix cannot see network traffic, only CPU and memory."},
			})
			continue
		}

		// Right-sizing against the busiest pod's 95th percentile.
		var reqC, reqM float64
		for _, p := range w.pods {
			reqC += p.cpuReq
			reqM += p.memReq
		}
		if reqC == 0 && reqM == 0 {
			continue
		}
		reqC, reqM = reqC/n, reqM/n
		recC := math.Max(0.01, math.Ceil(w.cpuP95Max*cpuHeadroom/0.01)*0.01)
		recM := math.Max(32<<20, math.Ceil(w.memP95Max*memHeadroom/(16<<20))*(16<<20))
		var saveC, saveM float64
		var ev []string
		var parts []string
		if reqC > 0 && (reqC-recC)/reqC*100 >= minShrinkPct {
			saveC = (reqC - recC) * n * r.cpuCore
			ev = append(ev, fmt.Sprintf("CPU: request %s per pod, 95th percentile use %s (busiest pod), average %s. Suggested request %s (p95 × %.1f).", cores(reqC), cores(w.cpuP95Max), cores(w.CPUUsed/n), cores(recC), cpuHeadroom))
			parts = append(parts, fmt.Sprintf("CPU %s → %s", cores(reqC), cores(recC)))
		}
		memOK := !w.oom
		if memOK && reqM > 0 && (reqM-recM)/reqM*100 >= minShrinkPct {
			saveM = (reqM - recM) / gib * n * r.memGiB
			ev = append(ev, fmt.Sprintf("Memory: request %s per pod, 95th percentile use %s (busiest pod), average %s. Suggested request %s (p95 × %.1f).", mib(reqM), mib(w.memP95Max), mib(w.MemUsed*gib/n), mib(recM), memHeadroom))
			parts = append(parts, fmt.Sprintf("memory %s → %s", mib(reqM), mib(recM)))
		}
		if saveC+saveM < minSavings {
			continue
		}
		ev = append(ev,
			fmt.Sprintf("Priced at this cluster's blended rate: %s per core-month and %s per GiB-month, for %d pods.", money(r.cpuCore), money(r.memGiB), len(w.pods)),
			fmt.Sprintf("Usage window: %s from %s.", r.rep.Usage.Window, r.rep.Usage.Source))
		risk := "Low"
		var cav []string
		if saveM > 0 {
			risk = "Medium"
			cav = append(cav, "Memory spikes shorter than the 5-minute sampling step are not visible. Keep the memory limit unchanged so a spike is not killed earlier.")
		}
		if w.oom {
			ev = append(ev, "Memory left unchanged: a pod was OOMKilled recently, so its request may already be too low.")
		}
		if conf != "High" {
			risk = bump(risk)
			cav = append(cav, "Based on a single reading, not a day of history. Connect Prometheus for a safer recommendation.")
		}
		cmd := ""
		switch w.Kind {
		case "Deployment", "StatefulSet":
			var ps []string
			if saveC > 0 {
				ps = append(ps, fmt.Sprintf("cpu=%dm", int(math.Round(recC*1000))))
			}
			if saveM > 0 {
				ps = append(ps, fmt.Sprintf("memory=%dMi", int(math.Ceil(recM/(1<<20)))))
			}
			cmd = fmt.Sprintf("kubectl set resources %s/%s -n %s --requests=%s", strings.ToLower(w.Kind), w.Name, w.Namespace, strings.Join(ps, ","))
		}
		r.add(Opportunity{
			Type: TypeRightsize, Title: "Oversized requests", Namespace: w.Namespace, Resource: res,
			MonthlySavings: saveC + saveM, Risk: risk, Confidence: conf,
			Message:  fmt.Sprintf("%s %s/%s requests more than it uses: lower %s per pod to free about %s a month.", w.Kind, w.Namespace, w.Name, strings.Join(parts, " and "), money(saveC+saveM)),
			Evidence: ev,
			Action:   "Lower the requests in the workload's manifest (and keep limits as they are). The freed capacity becomes real savings once nodes are consolidated or scaled down.",
			Command:  cmd, Caveats: cav,
		})
	}
}

// nodeOpps finds node-level savings per node group.
func (r *run) nodeOpps() {
	groups := map[string][]*nodeRec{}
	var names []string
	for _, nr := range r.nodes {
		if nr.Role != "worker" || !nr.Ready {
			continue
		}
		if _, ok := groups[nr.Group]; !ok {
			names = append(names, nr.Group)
		}
		groups[nr.Group] = append(groups[nr.Group], nr)
	}
	sort.Strings(names)
	for _, g := range names {
		ns := groups[g]
		r.consolidate(g, ns)
		r.spot(g, ns)
		r.graviton(g, ns)
	}
}

func (r *run) consolidate(group string, ns []*nodeRec) {
	if len(ns) < 2 {
		return
	}
	var reqC, reqM, ovC, ovM, allocC, allocM, price float64
	for _, nr := range ns {
		for _, p := range nr.pods {
			if p.daemon {
				ovC += p.cpuEff
				ovM += p.memEff
				continue
			}
			reqC += p.cpuEff
			reqM += p.memEff
		}
		allocC += nr.allocCPU
		allocM += nr.allocMem
		price += nr.Monthly
	}
	n := float64(len(ns))
	perC, perM := allocC/n-ovC/n, allocM/n-ovM/n // room per node after daemons
	if perC <= 0 || perM <= 0 {
		return
	}
	need := math.Max(math.Ceil(reqC/(perC*packTarget)), math.Ceil(reqM/(perM*packTarget)))
	if need < 2 {
		need = 2 // keep two nodes for availability
	}
	if need >= n {
		return
	}
	saved := n - need
	save := saved / n * price
	pcpu, pmem := 100*reqC/(perC*n), 100*reqM/(perM*n)
	action := "Reduce the node group's desired size (or let Cluster Autoscaler consolidate), after checking PodDisruptionBudgets and zone spread. Right-sizing requests first makes the cut larger and safer."
	command := fmt.Sprintf("kubectl get nodes -l %s", groupSelector(ns[0], group))
	extra := []string{}
	title := "Fewer nodes would fit the workload"
	if p := r.pools[group]; p != nil && p.Provisioner == ProvKarpenter {
		command = "kubectl get nodepool " + group + " -o yaml"
		k := p.Karpenter
		switch {
		case k != nil && k.Found && k.Blocked != "":
			title = "NodePool is not consolidating"
			action = fmt.Sprintf("Karpenter sizes NodePool %s itself, so there is no node count to lower. It will not repack today because %s. Set spec.disruption.consolidationPolicy to WhenEmptyOrUnderutilized (and relax the budget) so Karpenter replaces underused nodes with fewer or cheaper ones.", group, k.Blocked)
			extra = append(extra, fmt.Sprintf("NodePool %s: consolidation policy %s, consolidateAfter %s%s.", group, dashIf(k.Policy), dashIf(k.ConsolidateAfter), budgetText(k)))
		case k != nil && k.Found:
			title = "NodePool is underused despite consolidation"
			action = fmt.Sprintf("NodePool %s already allows consolidation (%s), yet its pods would fit on fewer nodes. Something is keeping the nodes: check PodDisruptionBudgets, karpenter.sh/do-not-disrupt annotations, topology spread or anti-affinity, and whether consolidateAfter (%s) is long. Right-sizing requests lets Karpenter pack tighter.", group, dashIf(k.Policy), dashIf(k.ConsolidateAfter))
			extra = append(extra, fmt.Sprintf("NodePool %s: consolidation policy %s, consolidateAfter %s%s.", group, dashIf(k.Policy), dashIf(k.ConsolidateAfter), budgetText(k)))
		default:
			action = fmt.Sprintf("Karpenter sizes NodePool %s itself, so there is no node count to lower. Check its spec.disruption settings (consolidationPolicy WhenEmptyOrUnderutilized, budgets) and what blocks removal: PodDisruptionBudgets, karpenter.sh/do-not-disrupt, topology spread. Kurix could not read the NodePool object.", group)
		}
	}
	r.add(Opportunity{
		Type: TypeConsolidate, Title: title,
		Resource:       Resource{Kind: r.poolKind(group), Name: group},
		MonthlySavings: save, Risk: "Medium", Confidence: r.packConfidence(),
		Message: fmt.Sprintf("Node pool %s runs %d nodes, but its pods' requests would fit on %d at %.0f%% fill. Removing %d would save about %s a month.", group, len(ns), int(need), packTarget*100, int(saved), money(save)),
		Evidence: append([]string{
			fmt.Sprintf("Pods (without DaemonSets) request %s CPU and %.1f GiB across %d nodes: %.0f%% of CPU and %.0f%% of memory that is left after DaemonSets.", cores(reqC), reqM/gib, len(ns), pcpu, pmem),
			fmt.Sprintf("Each node offers %s CPU and %.1f GiB after DaemonSet overhead of %s and %.1f GiB.", cores(perC), perM/gib, cores(ovC/n), ovM/n/gib),
			fmt.Sprintf("Nodes needed at %.0f%% fill: %d, with a floor of 2 for availability. Node cost %s a month in this group.", packTarget*100, int(need), money(price)),
		}, extra...),
		Action:  action,
		Command: command,
		Caveats: []string{
			"Kurix does not check PodDisruptionBudgets, topology spread, affinity, taints or local storage when it counts nodes.",
			"Effective requests are max(request, average usage).",
		},
	})
}

func groupSelector(n *nodeRec, group string) string {
	for _, k := range []string{"eks.amazonaws.com/nodegroup", "karpenter.sh/nodepool", "kubernetes.azure.com/agentpool", "agentpool"} {
		if n.node.Labels[k] == group {
			return k + "=" + group
		}
	}
	return "node.kubernetes.io/instance-type=" + n.InstanceType
}

func (r *run) packConfidence() string {
	if r.usage != nil && r.usage.Confidence == "High" {
		return "High"
	}
	return "Medium" // requests are known exactly; usage only adds to them
}

// spot finds On-Demand nodes whose pods would tolerate an interruption.
func (r *run) spot(group string, ns []*nodeRec) {
	if r.rep.Provider != "aws" && r.rep.Provider != "azure" {
		return
	}
	disc := r.o.Settings.SpotDiscountPercent / 100
	if disc == 0 {
		disc = 0.65
		if r.rep.Provider == "azure" {
			disc = 0.70
		}
	}
	pool := r.pools[group]
	karp := pool != nil && pool.Provisioner == ProvKarpenter
	if karp && pool.Karpenter != nil && pool.Karpenter.Found && contains(pool.Karpenter.CapacityTypes, "spot") {
		return // the NodePool already allows Spot; Karpenter picks it when it is cheaper
	}
	var eligible []*nodeRec
	var save float64
	liveSpot := 0
	for _, nr := range ns {
		if nr.Spot {
			continue
		}
		ok, any := true, false
		for _, p := range nr.pods {
			if p.daemon {
				continue
			}
			any = true
			w := r.wls[p.wl]
			if w == nil || w.Kind != "Deployment" || w.specRepl < 2 || len(p.pvcs) > 0 || p.hostPath {
				ok = false
				break
			}
		}
		if ok && any {
			eligible = append(eligible, nr)
			s := nr.Monthly * disc
			// A live Spot quote beats the assumed discount.
			if r.rep.Provider == "aws" && r.o.AWS != nil && r.liveOK {
				c, cancel := context.WithTimeout(r.ctx, 15*time.Second)
				p, err := r.o.Prices.LiveAWS(c, r.o.AWS, r.regionOf(nr), nr.InstanceType, true)
				cancel()
				if err == nil && p.Spot > 0 && p.Spot < nr.HourlyPrice {
					s = (nr.HourlyPrice - p.Spot) * HoursPerMonth
					liveSpot++
				}
			}
			save += s
		}
	}
	if len(eligible) == 0 {
		return
	}
	var names []string
	for _, e := range eligible {
		names = append(names, e.Name)
	}
	action := "Add a Spot node group (several instance types, in more than one zone), move the replicated workloads to it, and keep a small On-Demand group for anything that cannot be interrupted."
	ev := []string{
		"Nodes: " + strings.Join(names, ", ") + ".",
		"Every non-DaemonSet pod on them belongs to a Deployment with 2 or more replicas, mounts no PersistentVolumeClaim and uses no hostPath.",
		fmt.Sprintf("Spot priced at %.0f%% below On-Demand (the default for %s; set your own under Pricing). Real Spot prices vary by instance type, zone and time.", disc*100, r.rep.Provider),
	}
	if liveSpot > 0 {
		ev[2] = fmt.Sprintf("Spot priced from the live AWS Spot price history for %d of %d node(s) (average over zones now); the rest use the assumed %.0f%% discount. Spot prices change over time.", liveSpot, len(eligible), disc*100)
	}
	command := ""
	if karp {
		command = "kubectl get nodepool " + group + " -o yaml"
		action = fmt.Sprintf("Add spot to NodePool %s: set the karpenter.sh/capacity-type requirement to [spot, on-demand]. Karpenter then uses Spot when it is available and falls back to On-Demand. Allow many instance types and zones, and keep PodDisruptionBudgets so interruptions are graceful.", group)
		if pool.Karpenter != nil && pool.Karpenter.Found {
			ev = append(ev, fmt.Sprintf("NodePool %s allows capacity types: %s.", group, dashIf(strings.Join(pool.Karpenter.CapacityTypes, ", "))))
		}
	}
	r.add(Opportunity{
		Type: TypeSpot, Title: "Run on Spot capacity",
		Resource:       Resource{Kind: r.poolKind(group), Name: group},
		MonthlySavings: save, Risk: "Medium", Confidence: "Medium",
		Message:  fmt.Sprintf("%d On-Demand node(s) in %s only run stateless, replicated Deployments. Spot capacity costs about %.0f%% less, saving roughly %s a month.", len(eligible), group, disc*100, money(save)),
		Evidence: ev,
		Action:   action,
		Command:  command,
		Caveats:  []string{"Spot nodes can be reclaimed with two minutes' notice (AWS) or less (Azure). Workloads need graceful shutdown and PodDisruptionBudgets.", "Kurix does not check replica spread, so two replicas may sit on the same node."},
	})
}

// graviton finds x86 AWS nodes with a cheaper Arm equivalent.
func (r *run) graviton(group string, ns []*nodeRec) {
	if r.rep.Provider != "aws" {
		return
	}
	pool := r.pools[group]
	karp := pool != nil && pool.Provisioner == ProvKarpenter
	if karp && pool.Karpenter != nil && pool.Karpenter.Found && contains(pool.Karpenter.Archs, "arm64") {
		return // the NodePool already allows Arm
	}
	var save float64
	var count int
	var from, to string
	for _, nr := range ns {
		if nr.Spot || nr.Arch == "arm64" {
			continue
		}
		arm, ok := ArmEquivalent(nr.InstanceType)
		if !ok {
			continue
		}
		p, _, ok := builtin("aws", r.rep.Region, arm)
		if !ok {
			continue
		}
		if cur, _, ok := builtin("aws", r.rep.Region, nr.InstanceType); ok && cur > 0 {
			ratio := p / cur
			save += nr.Monthly * (1 - ratio)
			count++
			from, to = nr.InstanceType, arm
		}
	}
	if count == 0 {
		return
	}
	r.add(Opportunity{
		Type: TypeGraviton, Title: "Move to Graviton (Arm)",
		Resource:       Resource{Kind: r.poolKind(group), Name: group},
		MonthlySavings: save, Risk: "High", Confidence: "Low",
		Message: fmt.Sprintf("%d x86 node(s) in %s (%s) have a cheaper Graviton equivalent (%s), saving roughly %s a month.", count, group, from, to, money(save)),
		Evidence: []string{
			fmt.Sprintf("List prices: %s vs %s for the same size.", from, to),
			"Kurix cannot see whether your container images are built for arm64.",
		},
		Action:  gravitonAction(karp, group),
		Command: gravitonCommand(karp, group),
		Caveats: []string{"Images and native dependencies must support arm64. Mixed-architecture clusters need node selectors or tolerations."},
	})
}

func dashIf(s string) string {
	if s == "" {
		return "not set"
	}
	return s
}

func budgetText(k *KarpenterPool) string {
	if len(k.Budgets) == 0 {
		return ""
	}
	return "; budgets: " + strings.Join(k.Budgets, "; ")
}

func gravitonAction(karp bool, group string) string {
	if karp {
		return fmt.Sprintf("Check that every image has an arm64 variant (multi-arch manifest), then add arm64 to the kubernetes.io/arch requirement of NodePool %s (or create a separate Arm NodePool and move workloads over with a nodeSelector). Karpenter then picks the cheaper Arm instance types.", group)
	}
	return "Check that every image in the group has an arm64 variant (multi-arch manifest), test on a small Arm node group, then migrate."
}

func gravitonCommand(karp bool, group string) string {
	if karp {
		return "kubectl get nodepool " + group + " -o yaml"
	}
	return ""
}

// poolKind names what group is: a Karpenter NodePool or a node group.
func (r *run) poolKind(group string) string {
	if p := r.pools[group]; p != nil && p.Provisioner == ProvKarpenter {
		return "NodePool"
	}
	return "NodeGroup"
}

func sumMonthly(ns []*nodeRec) float64 {
	var t float64
	for _, n := range ns {
		t += n.Monthly
	}
	if t == 0 {
		return 1
	}
	return t
}
