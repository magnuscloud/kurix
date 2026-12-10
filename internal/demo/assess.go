package demo

import (
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// assessObjects give the networking, security and configuration
// assessments something to find. Every workload here is healthy, so the
// health view is unchanged; the problems are in how things are wired and
// configured:
//
//   - Service orders-internal selects app=order-api, but the pods are
//     app=orders-api (no endpoints).
//   - Service frontend-metrics targets the named port "metrics", which no
//     frontend container declares.
//   - LoadBalancer grafana never got an address (subnet discovery failed);
//     frontend-public is open to the internet.
//   - Ingress shop routes /legacy to a Service that does not exist;
//     shop-canary claims the same host and path with a wrong port; reports
//     uses a missing IngressClass and TLS Secret and routes to a failing
//     Service.
//   - Namespace legacy denies all ingress, which isolates billing-portal;
//     platform's only policy selects no pods; monitoring, analytics and ci
//     have none.
//   - debug-tools runs privileged as root with SYS_ADMIN; node-exporter
//     uses the host's network, PIDs and root filesystem; ci-runner runs as
//     a ServiceAccount bound to cluster-admin.
//   - A Role in platform grants "*", ops-team may read every Secret, and
//     every authenticated user gets the view role.
//   - analytics is at 94% of its memory quota.
func assessObjects(now time.Time) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	day := 24 * time.Hour
	t, f := true, false
	root, uid := int64(0), int64(65534)
	var objs []runtime.Object

	for _, n := range []struct {
		name string
		psa  string
	}{
		{"default", ""}, {"kube-system", ""}, {"kube-public", ""}, {"kube-node-lease", ""},
		{"application-dev", ""}, {"platform", "baseline"}, {"analytics", ""}, {"monitoring", "privileged"},
		{"ci", ""}, {"legacy", "restricted"},
	} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n.name, CreationTimestamp: ago(40 * day),
			Labels: map[string]string{"kubernetes.io/metadata.name": n.name}}}
		if n.psa != "" {
			ns.Labels["pod-security.kubernetes.io/enforce"] = n.psa
		}
		objs = append(objs, ns)
	}

	// Cluster DNS: CoreDNS behind kube-dns, two ready replicas.
	objs = append(objs, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-dns", Labels: map[string]string{"k8s-app": "kube-dns"}},
		Spec: corev1.ServiceSpec{ClusterIP: "10.96.0.10", Selector: map[string]string{"app": "coredns"},
			Ports: []corev1.ServicePort{{Name: "dns", Port: 53, Protocol: corev1.ProtocolUDP}, {Name: "dns-tcp", Port: 53, Protocol: corev1.ProtocolTCP}}},
	})

	// Services wired to the wrong pods or ports.
	objs = append(objs,
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "orders-internal"},
			Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "order-api"},
				Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(8080), Protocol: corev1.ProtocolTCP}}},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "frontend-metrics"},
			Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "frontend"},
				Ports: []corev1.ServicePort{{Name: "metrics", Port: 9090, TargetPort: intstr.FromString("metrics"), Protocol: corev1.ProtocolTCP}}},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "frontend-public"},
			Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: map[string]string{"app": "frontend"},
				Ports: []corev1.ServicePort{{Name: "https", Port: 443, TargetPort: intstr.FromInt(8080), Protocol: corev1.ProtocolTCP}}},
			Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{
				{Hostname: "a1b2c3d4e5f6-1234567890.us-east-1.elb.amazonaws.com"}}}},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "grafana", Annotations: map[string]string{
				"service.beta.kubernetes.io/aws-load-balancer-scheme": "internal"}},
			Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: map[string]string{"app": "grafana"},
				Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(3000), Protocol: corev1.ProtocolTCP}}},
		},
		event("monitoring", "grafana.lb", "Service", "grafana", corev1.EventTypeWarning, "SyncLoadBalancerFailed",
			"Error syncing load balancer: failed to ensure load balancer: could not find any suitable subnets for creating the ELB",
			"service-controller", 9, now.Add(-6*time.Minute)),
		service("legacy", "billing-portal", 0),
	)

	// Healthy workloads with security problems.
	objs = append(objs, demoWorkload("monitoring", "grafana", "grafana/grafana:11.3.0", 1, ago(9*day), func(s *corev1.PodSpec) {
		s.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 3000}}
		s.SecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: &t, RunAsUser: &uid}
		limits(&s.Containers[0], "100m", "128Mi", "256Mi")
		s.Containers[0].ReadinessProbe = httpProbe("/api/health", 3000)
	})...)
	objs = append(objs, demoWorkload("application-dev", "debug-tools", "busybox:latest", 1, ago(2*day), func(s *corev1.PodSpec) {
		s.Containers[0].Command = []string{"sleep", "infinity"}
		s.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: &t, RunAsUser: &root,
			Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_ADMIN", "NET_ADMIN"}}}
	})...)
	objs = append(objs, demoWorkload("ci", "ci-runner", "example.com/ci-runner:4.2.0", 1, ago(20*day), func(s *corev1.PodSpec) {
		s.ServiceAccountName = "deployer"
		limits(&s.Containers[0], "500m", "512Mi", "1Gi")
	})...)
	objs = append(objs, demoWorkload("legacy", "billing-portal", "example.com/billing-portal:1.0.7", 1, ago(30*day), func(s *corev1.PodSpec) {
		s.SecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: &t, RunAsUser: &uid,
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}
		s.Containers[0].SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: &f, ReadOnlyRootFilesystem: &t,
			Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
		limits(&s.Containers[0], "100m", "128Mi", "256Mi")
		s.Containers[0].ReadinessProbe = httpProbe("/healthz", 8080)
		s.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}
	})...)

	hostPathType := corev1.HostPathDirectory
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring", Name: "node-exporter", CreationTimestamp: ago(30 * day)},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "node-exporter"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "node-exporter"}},
				Spec: corev1.PodSpec{
					HostNetwork: true, HostPID: true,
					Containers: []corev1.Container{{Name: "node-exporter", Image: "quay.io/prometheus/node-exporter:v1.8.2",
						Args:         []string{"--path.rootfs=/host"},
						Ports:        []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9100}},
						VolumeMounts: []corev1.VolumeMount{{Name: "root", MountPath: "/host", ReadOnly: true}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}}}},
					Volumes: []corev1.Volume{{Name: "root", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/", Type: &hostPathType}}}},
				},
			},
		},
		Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 2, CurrentNumberScheduled: 2, NumberReady: 2, NumberAvailable: 2, UpdatedNumberScheduled: 2},
	}
	objs = append(objs, ds)
	for i, n := range []string{"ip-10-0-2-21", "ip-10-0-2-22"} {
		p := pod("monitoring", fmt.Sprintf("node-exporter-%c8k2x", 'a'+rune(i)), "node-exporter", ds.Spec.Template.Spec.Containers[0].Image, n, "", ago(30*day))
		p.Spec = *ds.Spec.Template.Spec.DeepCopy()
		p.Spec.NodeName = n
		p.Labels = map[string]string{"app": "node-exporter"}
		p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "DaemonSet", Name: ds.Name, Controller: &t}}
		objs = append(objs, p)
	}

	// Ingress.
	nginx := "nginx"
	internal := "nginx-internal"
	prefix := networkingv1.PathTypePrefix
	route := func(path, svc string, port int32, portName string) networkingv1.HTTPIngressPath {
		be := &networkingv1.IngressServiceBackend{Name: svc, Port: networkingv1.ServiceBackendPort{Number: port, Name: portName}}
		return networkingv1.HTTPIngressPath{Path: path, PathType: &prefix, Backend: networkingv1.IngressBackend{Service: be}}
	}
	addr := networkingv1.IngressLoadBalancerStatus{Ingress: []networkingv1.IngressLoadBalancerIngress{{Hostname: "k8s-platform-ingress-5f2c9a1b.elb.us-east-1.amazonaws.com"}}}
	objs = append(objs,
		&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "nginx", Annotations: map[string]string{networkingv1.AnnotationIsDefaultIngressClass: "true"}},
			Spec: networkingv1.IngressClassSpec{Controller: "k8s.io/ingress-nginx"}},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "shop"},
			Spec: networkingv1.IngressSpec{IngressClassName: &nginx,
				TLS: []networkingv1.IngressTLS{{Hosts: []string{"shop.example.com"}, SecretName: "shop-tls"}},
				Rules: []networkingv1.IngressRule{{Host: "shop.example.com", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{route("/", "frontend", 80, ""), route("/api", "orders-api", 80, ""),
						route("/pay", "payment-service", 80, ""), route("/legacy", "legacy-frontend", 80, "")}}}}}},
			Status: networkingv1.IngressStatus{LoadBalancer: addr},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "shop-canary"},
			Spec: networkingv1.IngressSpec{IngressClassName: &nginx,
				Rules: []networkingv1.IngressRule{{Host: "shop.example.com", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{route("/", "frontend", 8080, "")}}}}}},
			Status: networkingv1.IngressStatus{LoadBalancer: addr},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Namespace: "platform", Name: "reports"},
			Spec: networkingv1.IngressSpec{IngressClassName: &internal,
				TLS: []networkingv1.IngressTLS{{Hosts: []string{"reports.internal.example.com"}, SecretName: "reports-tls"}},
				Rules: []networkingv1.IngressRule{{Host: "reports.internal.example.com", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{route("/", "report-generator", 80, "")}}}}}},
		},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "shop-tls"}, Type: corev1.SecretTypeTLS,
			Data: map[string][]byte{"tls.crt": []byte("demo-placeholder"), "tls.key": []byte("demo-placeholder")}},
	)

	// NetworkPolicies.
	ingressOnly := []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
	from := func(app string) []networkingv1.NetworkPolicyIngressRule {
		return []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}}}}}
	}
	anyone := []networkingv1.NetworkPolicyIngressRule{{}}
	objs = append(objs,
		netpol("application-dev", "default-deny-ingress", nil, ingressOnly, nil),
		netpol("application-dev", "allow-from-ingress", &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"frontend", "orders-api", "payment-service"}}}}, ingressOnly, anyone),
		netpol("application-dev", "allow-internal", &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"checkout-service", "notification-worker", "debug-tools"}}}}, ingressOnly, from("orders-api")),
		netpol("platform", "allow-ingress-controller", &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ingress-controller"}}, ingressOnly, anyone),
		netpol("legacy", "deny-all", nil, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}, nil),
	)

	// RBAC.
	objs = append(objs,
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "cluster-admin", Labels: map[string]string{"kubernetes.io/bootstrapping": "rbac-defaults"}},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}, {NonResourceURLs: []string{"*"}, Verbs: []string{"*"}}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "cluster-admin", Labels: map[string]string{"kubernetes.io/bootstrapping": "rbac-defaults"}},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-admin"},
			Subjects: []rbacv1.Subject{{Kind: "Group", Name: "system:masters"}}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view", Labels: map[string]string{"kubernetes.io/bootstrapping": "rbac-defaults"}},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods", "services", "configmaps"}, Verbs: []string{"get", "list", "watch"}}}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "ci", Name: "deployer"}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ci-deployer-admin"},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-admin"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "ci", Name: "deployer"}}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "ops-read-all"},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods", "secrets", "configmaps"}, Verbs: []string{"get", "list", "watch"}}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ops-team-read-all"},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "ops-read-all"},
			Subjects: []rbacv1.Subject{{Kind: "Group", Name: "ops-team"}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "everyone-can-view"},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{{Kind: "Group", Name: "system:authenticated"}}},
		&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "platform", Name: "platform-operator"},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "platform", Name: "platform-operator"},
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "platform-operator"},
			Subjects: []rbacv1.Subject{{Kind: "User", Name: "jane@example.com"}}},
	)

	// Quotas.
	q := func(ns, name string, hard, used map[corev1.ResourceName]string) *corev1.ResourceQuota {
		rq := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{}}, Status: corev1.ResourceQuotaStatus{Hard: corev1.ResourceList{}, Used: corev1.ResourceList{}}}
		for k, v := range hard {
			rq.Spec.Hard[k] = resource.MustParse(v)
			rq.Status.Hard[k] = resource.MustParse(v)
		}
		for k, v := range used {
			rq.Status.Used[k] = resource.MustParse(v)
		}
		return rq
	}
	objs = append(objs, &corev1.LimitRange{
		ObjectMeta: metav1.ObjectMeta{Namespace: "platform", Name: "default-limits"},
		Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{
			Type:           corev1.LimitTypeContainer,
			Default:        corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("512Mi")},
			DefaultRequest: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
		}}},
	})
	objs = append(objs,
		q("analytics", "analytics-quota",
			map[corev1.ResourceName]string{corev1.ResourceRequestsCPU: "8", corev1.ResourceRequestsMemory: "32Gi", corev1.ResourcePods: "10"},
			map[corev1.ResourceName]string{corev1.ResourceRequestsCPU: "6500m", corev1.ResourceRequestsMemory: "30Gi", corev1.ResourcePods: "6"}),
		q("platform", "platform-quota",
			map[corev1.ResourceName]string{corev1.ResourceRequestsCPU: "16", corev1.ResourceRequestsMemory: "64Gi", corev1.ResourcePods: "50"},
			map[corev1.ResourceName]string{corev1.ResourceRequestsCPU: "2", corev1.ResourceRequestsMemory: "4Gi", corev1.ResourcePods: "4"}),
	)
	return objs
}

func netpol(ns, name string, sel *metav1.LabelSelector, types []networkingv1.PolicyType, rules []networkingv1.NetworkPolicyIngressRule) *networkingv1.NetworkPolicy {
	p := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: networkingv1.NetworkPolicySpec{PolicyTypes: types, Ingress: rules}}
	if sel != nil {
		p.Spec.PodSelector = *sel
	}
	return p
}

// demoWorkload is a healthy Deployment with its ReplicaSet and pods.
func demoWorkload(ns, name, image string, replicas int32, created metav1.Time, mutate func(*corev1.PodSpec)) []runtime.Object {
	d := deployment(ns, name, image, replicas, replicas, created)
	mutate(&d.Spec.Template.Spec)
	d.Annotations = map[string]string{"deployment.kubernetes.io/revision": "1"}
	rsName := name + "-6b8d4f"
	objs := []runtime.Object{d, replicaSet(d, rsName, 1, replicas, replicas, created)}
	workers := []string{"ip-10-0-2-21", "ip-10-0-2-22"}
	for i := int32(0); i < replicas; i++ {
		p := pod(ns, fmt.Sprintf("%s-%c9wzt", rsName, 'a'+rune(i)), name, image, workers[int(i)%2], "", created)
		p.Spec = *d.Spec.Template.Spec.DeepCopy()
		p.Spec.NodeName = workers[int(i)%2]
		p.Labels = map[string]string{"app": name}
		objs = append(objs, p)
	}
	return objs
}
