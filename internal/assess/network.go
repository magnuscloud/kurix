package assess

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func (a *run) network() {
	a.services()
	a.dns()
	a.ingresses()
	a.policies()
}

// workloadOf is the workload behind a Service's pods, for root cause.
func (a *run) workloadOf(b *backend) *Resource {
	for _, p := range b.pods {
		if o, ok := a.owner[key(p.Namespace, p.Name)]; ok {
			return &o
		}
	}
	return nil
}

func (a *run) services() {
	keys := make([]string, 0, len(a.backends))
	for k := range a.backends {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b := a.backends[k]
		svc := b.svc
		res := Resource{Kind: "Service", Namespace: svc.Namespace, Name: svc.Name}
		if svc.Spec.Type == corev1.ServiceTypeLoadBalancer {
			a.loadBalancer(svc, res)
		}
		if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 {
			continue // endpoints are managed by hand or outside the cluster
		}
		sel := selectorString(svc.Spec.Selector)
		sliceEv := "EndpointSlices: no ready endpoints"
		if !b.sliceSeen {
			sliceEv = "EndpointSlices: none for this Service"
		}
		switch {
		case b.sliceUp > 0:
			// The endpoints controller (or a manual slice) found backends.
		case len(b.pods) == 0:
			ev := []string{"spec.selector: " + sel, "Pods matching the selector in " + svc.Namespace + ": 0", sliceEv}
			if near := a.nearLabels(svc.Namespace, svc.Spec.Selector); near != "" {
				ev = append(ev, near)
			}
			a.add("NET-01", "", res, fmt.Sprintf("Selector %s matches no pod in namespace %s, so the Service has no endpoints and every connection to it fails.", sel, svc.Namespace),
				ev, "Make spec.selector match the labels of the pods that should serve it (or the pod template's labels).",
				fmt.Sprintf("kubectl get pods -n %s --show-labels", svc.Namespace))
		case b.ready == 0:
			var ev []string
			for _, p := range b.pods {
				ev = append(ev, fmt.Sprintf("Pod %s: not ready (%s)", p.Name, podWhy(p)))
			}
			ev = append(limit(ev, 5), sliceEv)
			f := a.add("NET-02", "", res, fmt.Sprintf("%s the selector %s but none is ready, so the Service has no endpoints.", plural(len(b.pods), "pod matches", "pods match"), sel),
				ev, "Fix the failing pods; the Service recovers on its own once one is ready.", "")
			f.Workload = a.workloadOf(b)
		}
		if len(b.pods) > 0 {
			a.targetPorts(b, res)
		}
	}
}

// nearLabels lists the values pods in the namespace carry for the
// selector's keys, to show a typo.
func (a *run) nearLabels(ns string, sel map[string]string) string {
	var parts []string
	keys := make([]string, 0, len(sel))
	for k := range sel {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vals := map[string]bool{}
		for _, p := range a.s.pods {
			if p.Namespace == ns {
				if v, ok := p.Labels[k]; ok {
					vals[v] = true
				}
			}
		}
		if len(vals) == 0 {
			parts = append(parts, fmt.Sprintf("no pod in %s has the label %q", ns, k))
			continue
		}
		var l []string
		for v := range vals {
			l = append(l, v)
		}
		sort.Strings(l)
		parts = append(parts, fmt.Sprintf("values of %q on pods in %s: %s", k, ns, strings.Join(limit(l, 8), ", ")))
	}
	return strings.Join(parts, "; ")
}

func (a *run) targetPorts(b *backend, res Resource) {
	svc := b.svc
	for _, sp := range svc.Spec.Ports {
		tp := sp.TargetPort
		if tp.Type == intstr.Int && tp.IntVal == 0 {
			tp = intstr.FromInt32(sp.Port)
		}
		declared := 0
		found := false
		var names []string
		for _, p := range b.pods {
			for _, c := range p.Spec.Containers {
				for _, cp := range c.Ports {
					if cp.Protocol != "" && sp.Protocol != "" && cp.Protocol != sp.Protocol {
						continue
					}
					declared++
					if cp.Name != "" {
						names = append(names, fmt.Sprintf("%s=%d", cp.Name, cp.ContainerPort))
					} else {
						names = append(names, fmt.Sprint(cp.ContainerPort))
					}
					if (tp.Type == intstr.String && cp.Name == tp.StrVal) || (tp.Type == intstr.Int && cp.ContainerPort == tp.IntVal) {
						found = true
					}
				}
			}
		}
		if found {
			continue
		}
		portName := fmt.Sprint(sp.Port)
		if sp.Name != "" {
			portName = sp.Name + " (" + portName + ")"
		}
		ev := []string{fmt.Sprintf("spec.ports[%s].targetPort: %s", portName, tp.String())}
		if declared > 0 {
			ev = append(ev, "container ports declared by the selected pods: "+strings.Join(limit(dedupe(names), 8), ", "))
		} else {
			ev = append(ev, "the selected pods declare no container ports")
		}
		switch {
		case tp.Type == intstr.String:
			a.add("NET-03", High, res, fmt.Sprintf("Port %s targets the named port %q, which no selected pod declares, so it has no endpoints.", portName, tp.StrVal),
				ev, "Name the container port "+tp.StrVal+" or point targetPort at the port number the app listens on.", "")
		case declared > 0:
			a.add("NET-03", Medium, res, fmt.Sprintf("Port %s forwards to %d, but the selected pods declare other ports; traffic will be refused if nothing listens on %d.", portName, tp.IntVal, tp.IntVal),
				ev, "Set targetPort to the port the container listens on.", "")
		}
	}
}

func dedupe(l []string) []string {
	seen := map[string]bool{}
	out := l[:0:0]
	for _, s := range l {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

var internalLB = map[string]string{
	"service.beta.kubernetes.io/aws-load-balancer-internal":   "",
	"service.beta.kubernetes.io/aws-load-balancer-scheme":     "internal",
	"service.beta.kubernetes.io/azure-load-balancer-internal": "true",
	"networking.gke.io/load-balancer-type":                    "Internal",
	"cloud.google.com/load-balancer-type":                     "Internal",
	"service.beta.kubernetes.io/oci-load-balancer-internal":   "true",
}

func (a *run) loadBalancer(svc *corev1.Service, res Resource) {
	var addrs []string
	for _, in := range svc.Status.LoadBalancer.Ingress {
		if in.Hostname != "" {
			addrs = append(addrs, in.Hostname)
		} else if in.IP != "" {
			addrs = append(addrs, in.IP)
		}
	}
	if len(addrs) == 0 {
		ev := []string{"status.loadBalancer.ingress: empty"}
		ev = append(ev, a.warnings["Service/"+key(svc.Namespace, svc.Name)]...)
		msg := "The LoadBalancer Service has no external address yet, so it cannot be reached from outside the cluster."
		if len(ev) == 1 {
			msg += " No Warning events explain why; check the cloud controller or load balancer controller logs."
		}
		a.add("NET-04", "", res, msg, ev, "Check the Service's events and the load balancer controller; common causes are missing subnet tags, quota, or an unsupported annotation.",
			fmt.Sprintf("kubectl describe service -n %s %s", svc.Namespace, svc.Name))
	}
	for k, v := range internalLB {
		if got, ok := svc.Annotations[k]; ok && (v == "" && got != "false" || strings.EqualFold(got, v)) {
			return
		}
	}
	if len(svc.Spec.LoadBalancerSourceRanges) > 0 {
		return
	}
	ev := []string{"spec.type: LoadBalancer", "spec.loadBalancerSourceRanges: not set", "no internal load balancer annotation"}
	if len(addrs) > 0 {
		ev = append(ev, "status.loadBalancer.ingress: "+strings.Join(addrs, ", "))
	}
	var ports []string
	for _, p := range svc.Spec.Ports {
		ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
	}
	a.add("NET-05", "", res, "The load balancer accepts traffic from any address on "+strings.Join(ports, ", ")+".",
		ev, "If it should not be public, add the internal annotation for your cloud, or restrict spec.loadBalancerSourceRanges to known CIDRs.", "")
}

func (a *run) dns() {
	if !a.s.readable["services"] {
		return
	}
	var dns *backend
	for _, b := range a.backends {
		if b.svc.Namespace == "kube-system" && (b.svc.Name == "kube-dns" || b.svc.Labels["k8s-app"] == "kube-dns") {
			if dns == nil || b.svc.Name == "kube-dns" {
				dns = b
			}
		}
	}
	if dns == nil {
		a.add("NET-06", "", Resource{Kind: "Service", Namespace: "kube-system", Name: "kube-dns"},
			"No cluster DNS Service (kube-dns, or a Service labelled k8s-app=kube-dns) exists in kube-system, so Service names cannot be resolved.",
			[]string{"Services in kube-system named kube-dns or labelled k8s-app=kube-dns: 0"},
			"Install or restore CoreDNS (on EKS and AKS it is a managed add-on).", "kubectl get svc,deploy -n kube-system")
		return
	}
	res := Resource{Kind: "Service", Namespace: dns.svc.Namespace, Name: dns.svc.Name}
	up := dns.ready
	if dns.sliceUp > up {
		up = dns.sliceUp
	}
	switch {
	case !dns.hasReady():
		var ev []string
		for _, p := range dns.pods {
			ev = append(ev, fmt.Sprintf("Pod %s: not ready (%s)", p.Name, podWhy(p)))
		}
		if len(dns.pods) == 0 {
			ev = append(ev, "Pods matching "+selectorString(dns.svc.Spec.Selector)+": 0")
		}
		f := a.add("NET-06", "", res, "The cluster DNS Service has no ready endpoints, so name lookups in every pod fail or time out.",
			limit(ev, 5), "Fix the CoreDNS pods first; most other failures follow from this one.", "kubectl get pods -n kube-system -l k8s-app=kube-dns")
		f.Workload = a.workloadOf(dns)
	case up == 1:
		a.add("NET-07", "", res, "Only one DNS pod is ready; if it restarts or its node fails, lookups fail cluster-wide.",
			[]string{fmt.Sprintf("ready DNS pods: 1 of %d", max(len(dns.pods), 1))}, "Run at least two CoreDNS replicas on different nodes.", "")
	}
}

func (a *run) ingresses() {
	if !a.s.readable["ingresses"] {
		return
	}
	classes := map[string]bool{}
	hasDefault := false
	for _, c := range a.s.ingressClasses {
		classes[c.Name] = true
		if c.Annotations[networkingv1.AnnotationIsDefaultIngressClass] == "true" {
			hasDefault = true
		}
	}
	type claim struct{ ing, class string }
	routes := map[string][]claim{}
	secretDenied := false

	for i := range a.s.ingresses {
		ing := &a.s.ingresses[i]
		res := Resource{Kind: "Ingress", Namespace: ing.Namespace, Name: ing.Name}
		class := ""
		if ing.Spec.IngressClassName != nil {
			class = *ing.Spec.IngressClassName
		}
		legacy := ing.Annotations["kubernetes.io/ingress.class"]
		if a.s.readable["ingressclasses"] {
			switch {
			case class != "" && !classes[class]:
				var known []string
				for c := range classes {
					known = append(known, c)
				}
				sort.Strings(known)
				a.add("NET-11", "", res, fmt.Sprintf("spec.ingressClassName is %q but no IngressClass of that name exists, so no controller serves this Ingress.", class),
					[]string{"spec.ingressClassName: " + class, "IngressClasses: " + orNone(known)}, "Use one of the existing IngressClass names.", "kubectl get ingressclass")
			case class == "" && legacy == "" && !hasDefault:
				a.add("NET-11", "", res, "The Ingress names no class and no IngressClass is marked default, so no controller may pick it up.",
					[]string{"spec.ingressClassName: not set", "annotation kubernetes.io/ingress.class: not set", "default IngressClass: none"},
					"Set spec.ingressClassName, or mark one IngressClass with ingressclass.kubernetes.io/is-default-class: \"true\".", "kubectl get ingressclass")
			}
		}
		if class == "" {
			class = legacy
		}

		type ref struct {
			path string
			be   *networkingv1.IngressServiceBackend
		}
		var refs []ref
		if d := ing.Spec.DefaultBackend; d != nil && d.Service != nil {
			refs = append(refs, ref{"defaultBackend", d.Service})
		}
		for _, rule := range ing.Spec.Rules {
			host := rule.Host
			if host == "" {
				host = "*"
			}
			if rule.HTTP == nil {
				continue
			}
			for _, p := range rule.HTTP.Paths {
				path := p.Path
				if path == "" {
					path = "/"
				}
				routes[host+path] = append(routes[host+path], claim{ing.Namespace + "/" + ing.Name, class})
				if p.Backend.Service != nil {
					refs = append(refs, ref{host + path, p.Backend.Service})
				}
			}
		}
		reported := map[string]bool{}
		for _, r := range refs {
			be := r.be
			port := be.Port.Name
			if port == "" {
				port = fmt.Sprint(be.Port.Number)
			}
			id := be.Name + ":" + port
			if reported[id] {
				continue
			}
			b := a.backends[key(ing.Namespace, be.Name)]
			if b == nil {
				if a.s.readable["services"] {
					reported[id] = true
					a.add("NET-08", "", res, fmt.Sprintf("Route %s points to Service %s, which does not exist in %s, so the controller answers 503.", r.path, be.Name, ing.Namespace),
						[]string{fmt.Sprintf("rule %s → service %s port %s", r.path, be.Name, port), "Service " + ing.Namespace + "/" + be.Name + ": not found"},
						"Create the Service or correct the backend name.", fmt.Sprintf("kubectl get svc -n %s", ing.Namespace))
				}
				continue
			}
			okPort := false
			var have []string
			for _, sp := range b.svc.Spec.Ports {
				have = append(have, fmt.Sprintf("%s:%d", nameOr(sp.Name, "-"), sp.Port))
				if (be.Port.Name != "" && sp.Name == be.Port.Name) || (be.Port.Name == "" && sp.Port == be.Port.Number) {
					okPort = true
				}
			}
			if !okPort {
				reported[id] = true
				a.add("NET-09", "", res, fmt.Sprintf("Route %s uses port %s of Service %s, which the Service does not define.", r.path, port, be.Name),
					[]string{fmt.Sprintf("rule %s → service %s port %s", r.path, be.Name, port), "Service ports (name:port): " + strings.Join(have, ", ")},
					"Use one of the Service's port names or numbers.", "")
				continue
			}
			if len(b.svc.Spec.Selector) > 0 && !b.hasReady() {
				reported[id] = true
				ev := []string{fmt.Sprintf("rule %s → service %s port %s", r.path, be.Name, port), fmt.Sprintf("Service %s: 0 ready endpoints (%s)", be.Name, plural(len(b.pods), "matching pod", "matching pods"))}
				f := a.add("NET-10", "", res, fmt.Sprintf("Route %s reaches Service %s, which has no ready endpoints, so requests get 503.", r.path, be.Name),
					ev, "Fix the Service's backends (see the Service finding).", "")
				f.Workload = a.workloadOf(b)
			}
		}

		for _, t := range ing.Spec.TLS {
			if t.SecretName == "" || secretDenied {
				continue
			}
			_, err := a.cs.CoreV1().Secrets(ing.Namespace).Get(a.ctx, t.SecretName, metav1.GetOptions{})
			// Only existence matters; the Secret's data is dropped here.
			switch {
			case apierrors.IsNotFound(err):
				a.add("NET-12", "", res, fmt.Sprintf("TLS Secret %s does not exist in %s, so HTTPS for %s falls back to the controller's default certificate or fails.", t.SecretName, ing.Namespace, orNone(t.Hosts)),
					[]string{"spec.tls.secretName: " + t.SecretName, "hosts: " + orNone(t.Hosts), "Secret " + ing.Namespace + "/" + t.SecretName + ": not found"},
					"Create the certificate Secret (for example with cert-manager) or fix the name.", "")
			case apierrors.IsForbidden(err):
				secretDenied = true
				a.notes = append(a.notes, "Ingress TLS Secrets were not checked: Kurix may not get secrets (it would only check that they exist).")
			}
		}
		if len(ing.Status.LoadBalancer.Ingress) == 0 {
			ev := []string{"status.loadBalancer.ingress: empty"}
			ev = append(ev, a.warnings["Ingress/"+key(ing.Namespace, ing.Name)]...)
			a.add("NET-14", "", res, "No ingress controller has published an address for this Ingress yet.", ev,
				"Check that a controller for its class is running.", "")
		}
	}
	hosts := make([]string, 0, len(routes))
	for h := range routes {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		cl := routes[h]
		byClass := map[string][]string{}
		for _, c := range cl {
			if !contains(byClass[c.class], c.ing) {
				byClass[c.class] = append(byClass[c.class], c.ing)
			}
		}
		for class, ings := range byClass {
			if len(ings) < 2 {
				continue
			}
			ns, name, _ := strings.Cut(ings[0], "/")
			a.add("NET-13", "", Resource{Kind: "Ingress", Namespace: ns, Name: name},
				fmt.Sprintf("%s is routed by %d Ingresses of class %s: %s.", h, len(ings), nameOr(class, "(none)"), strings.Join(ings, ", ")),
				[]string{"host+path: " + h, "Ingresses: " + strings.Join(ings, ", ")}, "Keep one Ingress per host and path.", "")
		}
	}
}

func (a *run) policies() {
	if !a.s.readable["networkpolicies"] || !a.s.readable["pods"] {
		return
	}
	byNS := map[string][]*networkingv1.NetworkPolicy{}
	for i := range a.s.policies {
		p := &a.s.policies[i]
		byNS[p.Namespace] = append(byNS[p.Namespace], p)
	}
	podsByNS := map[string][]*corev1.Pod{}
	hostNet := map[string]int{}
	for i := range a.s.pods {
		p := &a.s.pods[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if p.Spec.HostNetwork {
			hostNet[p.Namespace]++
			continue
		}
		podsByNS[p.Namespace] = append(podsByNS[p.Namespace], p)
	}
	nss := make([]string, 0, len(podsByNS))
	for ns := range podsByNS {
		nss = append(nss, ns)
	}
	sort.Strings(nss)
	for _, ns := range nss {
		if a.skipNS(ns) {
			continue
		}
		if len(byNS[ns]) == 0 {
			ev := []string{"NetworkPolicies in " + ns + ": 0"}
			if n := hostNet[ns]; n > 0 {
				ev = append(ev, fmt.Sprintf("%s with hostNetwork not counted (NetworkPolicy does not apply to them)", plural(n, "pod", "pods")))
			}
			a.add("NET-15", "", Resource{Kind: "Namespace", Name: ns},
				fmt.Sprintf("No NetworkPolicy exists in %s, so its %s traffic from any pod in the cluster.", ns, plural(len(podsByNS[ns]), "pod accepts", "pods accept")),
				ev,
				"Add a default-deny ingress policy and allow only the traffic each app needs.", "")
		}
	}

	// Which pods are isolated for ingress, and does any policy let traffic in?
	type iso struct {
		isolated bool
		rules    int
		by       []string
	}
	state := map[*corev1.Pod]*iso{}
	for ns, pols := range byNS {
		for _, pol := range pols {
			sel, err := metav1.LabelSelectorAsSelector(&pol.Spec.PodSelector)
			if err != nil {
				continue
			}
			ingress := len(pol.Spec.PolicyTypes) == 0
			for _, t := range pol.Spec.PolicyTypes {
				if t == networkingv1.PolicyTypeIngress {
					ingress = true
				}
			}
			matched := 0
			for _, p := range podsByNS[ns] {
				if !sel.Matches(labels.Set(p.Labels)) {
					continue
				}
				matched++
				if !ingress {
					continue
				}
				st := state[p]
				if st == nil {
					st = &iso{}
					state[p] = st
				}
				st.isolated = true
				st.rules += len(pol.Spec.Ingress)
				st.by = append(st.by, pol.Name)
			}
			if matched == 0 && len(podsByNS[ns]) > 0 && !a.skipNS(ns) {
				a.add("NET-16", "", Resource{Kind: "NetworkPolicy", Namespace: ns, Name: pol.Name},
					fmt.Sprintf("spec.podSelector %s matches none of the %s in %s, so the policy has no effect.", selectorText(sel), plural(len(podsByNS[ns]), "pod", "pods"), ns),
					[]string{"spec.podSelector: " + selectorText(sel), "pods in " + ns + " matching it: 0"}, "Fix the selector labels, or delete the unused policy.", "")
			}
		}
	}
	keys := make([]string, 0, len(a.backends))
	for k := range a.backends {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b := a.backends[k]
		if b.ready == 0 || a.skipNS(b.svc.Namespace) {
			continue
		}
		blocked := 0
		var by []string
		for _, p := range b.pods {
			if st := state[p]; st != nil && st.isolated && st.rules == 0 {
				blocked++
				by = append(by, st.by...)
			}
		}
		if blocked == 0 || blocked < len(b.pods) {
			continue
		}
		by = dedupe(by)
		a.add("NET-17", "", Resource{Kind: "Service", Namespace: b.svc.Namespace, Name: b.svc.Name},
			fmt.Sprintf("Every backend of this Service (%s) is selected by ingress policies with no allow rules (%s), so no client can reach it.", plural(len(b.pods), "pod", "pods"), strings.Join(by, ", ")),
			[]string{"NetworkPolicies isolating the backends: " + strings.Join(by, ", "), "ingress rules allowing traffic to them: 0", "(applies when the cluster's CNI enforces NetworkPolicy)"},
			"Add a NetworkPolicy that allows ingress to these pods from their clients.", "")
	}
}

func selectorText(s labels.Selector) string {
	if s.Empty() {
		return "{} (all pods)"
	}
	return s.String()
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

func nameOr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
