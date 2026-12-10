package assess

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func (a *run) config() {
	// LimitRange defaults fill requests and limits at admission, so a
	// template without them is fine in such a namespace.
	defReq := map[string]map[corev1.ResourceName]bool{}
	defLim := map[string]map[corev1.ResourceName]bool{}
	for _, lr := range a.s.limitRanges {
		for _, it := range lr.Spec.Limits {
			if it.Type != corev1.LimitTypeContainer {
				continue
			}
			for r := range it.DefaultRequest {
				set(defReq, lr.Namespace, r)
			}
			for r := range it.Default {
				set(defLim, lr.Namespace, r)
				set(defReq, lr.Namespace, r) // a default limit also becomes the request
			}
		}
	}
	svcSel := map[string][]labels.Selector{}
	for _, svc := range a.s.services {
		if len(svc.Spec.Selector) > 0 {
			svcSel[svc.Namespace] = append(svcSel[svc.Namespace], labels.SelectorFromSet(svc.Spec.Selector))
		}
	}

	for _, w := range a.workloads {
		if a.skipNS(w.Namespace) {
			continue
		}
		var noReq, noLim, latest, noProbe []string
		for _, c := range containers(w.spec) {
			var miss []string
			for _, r := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				_, req := c.c.Resources.Requests[r]
				_, lim := c.c.Resources.Limits[r] // a limit alone sets the request
				if !req && !lim && !defReq[w.Namespace][r] {
					miss = append(miss, string(r))
				}
			}
			if len(miss) > 0 {
				noReq = append(noReq, fmt.Sprintf("%s: resources.requests.%s not set", c.path("resources"), strings.Join(miss, ", ")))
			}
			if _, ok := c.c.Resources.Limits[corev1.ResourceMemory]; !ok && !defLim[w.Namespace][corev1.ResourceMemory] {
				noLim = append(noLim, c.path("resources.limits.memory")+": not set")
			}
			if mutableTag(c.c.Image) {
				latest = append(latest, c.path("image")+": "+c.c.Image)
			}
			if c.kind == "containers" && c.c.ReadinessProbe == nil {
				noProbe = append(noProbe, c.c.Name)
			}
		}
		res := w.Resource
		if len(noReq) > 0 {
			a.add("CFG-01", "", res, "Containers have no CPU or memory request, so the scheduler places them blind and they are evicted first under pressure.",
				limit(noReq, 6), "Set resources.requests for cpu and memory from observed usage (or add a LimitRange with defaults to the namespace).", "")
		}
		if len(noLim) > 0 {
			a.add("CFG-02", "", res, "Containers have no memory limit, so one leak can exhaust the node's memory.",
				limit(noLim, 6), "Set resources.limits.memory a little above peak usage.", "")
		}
		if len(latest) > 0 {
			a.add("CFG-04", "", res, "Images use latest or no tag, so a restart can pull a different build.",
				limit(latest, 6), "Pin a version tag or, better, a digest (image@sha256:…).", "")
		}
		served := false
		if w.Kind != "Job" && w.Kind != "CronJob" {
			for _, sel := range svcSel[w.Namespace] {
				if len(w.labels) > 0 && sel.Matches(labels.Set(w.labels)) {
					served = true
				}
			}
		}
		if served && len(noProbe) > 0 && len(noProbe) == len(w.spec.Containers) {
			a.add("CFG-03", "", res, "The workload backs a Service but has no readiness probe, so traffic reaches pods before they can serve it.",
				[]string{"readinessProbe: not set on " + strings.Join(noProbe, ", ")}, "Add a readinessProbe (an HTTP health endpoint or TCP check).", "")
		}
	}

	// Namespaces: quotas and Pod Security Admission.
	withPods := map[string]int{}
	for _, p := range a.s.pods {
		if p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
			withPods[p.Namespace]++
		}
	}
	quotaNS := map[string]bool{}
	for _, q := range a.s.quotas {
		quotaNS[q.Namespace] = true
		if a.skipNS(q.Namespace) {
			continue
		}
		var full, near []string
		names := make([]string, 0, len(q.Status.Hard))
		for r := range q.Status.Hard {
			names = append(names, string(r))
		}
		sort.Strings(names)
		for _, n := range names {
			hard := q.Status.Hard[corev1.ResourceName(n)]
			used, ok := q.Status.Used[corev1.ResourceName(n)]
			if !ok || hard.IsZero() {
				continue
			}
			pct := used.AsApproximateFloat64() / hard.AsApproximateFloat64() * 100
			line := fmt.Sprintf("%s: used %s of %s (%.0f%%)", n, used.String(), hard.String(), pct)
			switch {
			case pct >= 100:
				full = append(full, line)
			case pct >= 90:
				near = append(near, line)
			}
		}
		res := Resource{Kind: "ResourceQuota", Namespace: q.Namespace, Name: q.Name}
		if len(full) > 0 {
			a.add("CFG-06", High, res, "The quota is used up: new pods or objects that need "+quotaNames(full)+" are rejected in "+q.Namespace+".",
				append(full, near...), "Raise the quota or free capacity in the namespace.", fmt.Sprintf("kubectl describe resourcequota -n %s %s", q.Namespace, q.Name))
		} else if len(near) > 0 {
			a.add("CFG-06", Medium, res, "The quota is over 90% used; the next scale-up or rollout may be rejected.",
				near, "Raise the quota or free capacity before the next rollout.", fmt.Sprintf("kubectl describe resourcequota -n %s %s", q.Namespace, q.Name))
		}
	}
	nss := make([]string, 0, len(withPods))
	for ns := range withPods {
		nss = append(nss, ns)
	}
	sort.Strings(nss)
	nsObj := map[string]*corev1.Namespace{}
	for i := range a.s.namespaces {
		nsObj[a.s.namespaces[i].Name] = &a.s.namespaces[i]
	}
	for _, ns := range nss {
		if a.skipNS(ns) {
			continue
		}
		res := Resource{Kind: "Namespace", Name: ns}
		if a.s.readable["resourcequotas"] && !quotaNS[ns] {
			a.add("CFG-05", "", res, fmt.Sprintf("Namespace %s has %s and no ResourceQuota, so nothing caps what it can consume.", ns, plural(withPods[ns], "pod", "pods")),
				[]string{"ResourceQuotas in " + ns + ": 0"}, "Add a ResourceQuota for requests.cpu, requests.memory and pods.", "")
		}
		if n := nsObj[ns]; n != nil {
			level := n.Labels["pod-security.kubernetes.io/enforce"]
			if level == "" || level == "privileged" {
				ev := "label pod-security.kubernetes.io/enforce: not set"
				if level != "" {
					ev = "label pod-security.kubernetes.io/enforce: privileged"
				}
				a.add("CFG-07", "", res, "Pod Security Admission does not restrict pods in "+ns+", so privileged pods are accepted.",
					[]string{ev}, "Label the namespace pod-security.kubernetes.io/enforce=baseline (or restricted); try it first with the warn label.",
					fmt.Sprintf("kubectl label --dry-run=server --overwrite ns %s pod-security.kubernetes.io/enforce=baseline", ns))
			}
		}
	}
}

func quotaNames(lines []string) string {
	var out []string
	for _, l := range lines {
		n, _, _ := strings.Cut(l, ":")
		out = append(out, n)
	}
	return strings.Join(out, ", ")
}

func set(m map[string]map[corev1.ResourceName]bool, ns string, r corev1.ResourceName) {
	if m[ns] == nil {
		m[ns] = map[corev1.ResourceName]bool{}
	}
	m[ns][r] = true
}

// mutableTag reports whether an image reference has no tag, or latest,
// and no digest.
func mutableTag(image string) bool {
	if strings.Contains(image, "@") {
		return false
	}
	last := image[strings.LastIndex(image, "/")+1:]
	_, tag, ok := strings.Cut(last, ":")
	return !ok || tag == "latest"
}
