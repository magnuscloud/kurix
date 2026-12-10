package assess_test

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/inspect"
)

func run(t *testing.T, cs *fake.Clientset, o assess.Options) *assess.Report {
	t.Helper()
	r, err := assess.Run(context.Background(), inspect.New(cs, "test", "test"), o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func demoReport(t *testing.T, o assess.Options) *assess.Report {
	t.Helper()
	r, err := assess.Run(context.Background(), inspect.New(demo.Clientset(), demo.ContextName, "demo"), o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func find(r *assess.Report, check, res string) *assess.Finding {
	for i := range r.Findings {
		if f := &r.Findings[i]; f.Check == check && f.Resource.String() == res {
			return f
		}
	}
	return nil
}

func TestDemoFindings(t *testing.T) {
	r := demoReport(t, assess.Options{})
	want := []struct {
		check, res string
		sev        assess.Severity
		evidence   string // a substring of one evidence line
	}{
		{"NET-01", "Service application-dev/orders-internal", assess.High, `values of "app" on pods in application-dev: `},
		{"NET-02", "Service platform/report-generator", assess.Medium, "ImagePullBackOff"},
		{"NET-03", "Service application-dev/frontend-metrics", assess.High, "targetPort: metrics"},
		{"NET-04", "Service monitoring/grafana", assess.Medium, "could not find any suitable subnets"},
		{"NET-05", "Service application-dev/frontend-public", assess.Low, "loadBalancerSourceRanges: not set"},
		{"NET-08", "Ingress application-dev/shop", assess.High, "legacy-frontend: not found"},
		{"NET-09", "Ingress application-dev/shop-canary", assess.High, "port 8080"},
		{"NET-10", "Ingress platform/reports", assess.Medium, "0 ready endpoints"},
		{"NET-11", "Ingress platform/reports", assess.Medium, "nginx-internal"},
		{"NET-12", "Ingress platform/reports", assess.High, "reports-tls: not found"},
		{"NET-13", "Ingress application-dev/shop", assess.Medium, "shop.example.com/"},
		{"NET-14", "Ingress platform/reports", assess.Low, "status.loadBalancer.ingress: empty"},
		{"NET-15", "Namespace monitoring", assess.Medium, "NetworkPolicies in monitoring: 0"},
		{"NET-16", "NetworkPolicy platform/allow-ingress-controller", assess.Low, "app=ingress-controller"},
		{"NET-17", "Service legacy/billing-portal", assess.Medium, "deny-all"},
		{"SEC-01", "Deployment application-dev/debug-tools", assess.High, "privileged: true"},
		{"SEC-02", "DaemonSet monitoring/node-exporter", assess.High, "hostPID: true"},
		{"SEC-03", "DaemonSet monitoring/node-exporter", assess.High, "hostPath.path: /"},
		{"SEC-04", "Deployment application-dev/debug-tools", assess.High, "SYS_ADMIN"},
		{"SEC-05", "Deployment application-dev/debug-tools", assess.High, "runAsUser: 0"},
		{"SEC-06", "Deployment application-dev/frontend", assess.Medium, "runAsNonRoot"},
		{"SEC-07", "Deployment application-dev/frontend", assess.Low, "allowPrivilegeEscalation"},
		{"SEC-08", "Deployment ci/ci-runner", assess.High, "ci-deployer-admin"},
		{"RBAC-01", "ClusterRoleBinding ci-deployer-admin", assess.High, "ServiceAccount ci/deployer"},
		{"RBAC-02", "RoleBinding platform/platform-operator", assess.Medium, "resources=[*]"},
		{"RBAC-03", "ClusterRoleBinding ops-team-read-all", assess.Medium, "secrets"},
		{"RBAC-05", "ClusterRoleBinding everyone-can-view", assess.High, "system:authenticated"},
		{"CFG-01", "Deployment application-dev/frontend", assess.Medium, "requests.cpu, memory"},
		{"CFG-02", "Deployment application-dev/frontend", assess.Medium, "limits.memory"},
		{"CFG-03", "Deployment application-dev/frontend", assess.Low, "readinessProbe"},
		{"CFG-04", "Deployment application-dev/debug-tools", assess.Low, "busybox:latest"},
		{"CFG-05", "Namespace application-dev", assess.Low, "ResourceQuotas in application-dev: 0"},
		{"CFG-06", "ResourceQuota analytics/analytics-quota", assess.Medium, "requests.memory: used 30Gi of 32Gi (94%)"},
		{"CFG-07", "Namespace monitoring", assess.Low, "enforce: privileged"},
	}
	for _, w := range want {
		f := find(r, w.check, w.res)
		if f == nil {
			t.Errorf("%s on %s: not found", w.check, w.res)
			continue
		}
		if f.Severity != w.sev {
			t.Errorf("%s on %s: severity %s, want %s", w.check, w.res, f.Severity, w.sev)
		}
		if !strings.Contains(strings.Join(f.Evidence, "\n"), w.evidence) {
			t.Errorf("%s on %s: evidence %q lacks %q", w.check, w.res, f.Evidence, w.evidence)
		}
	}
	if f := find(r, "NET-02", "Service platform/report-generator"); f == nil || f.Workload == nil || f.Workload.String() != "Deployment platform/report-generator" {
		t.Errorf("NET-02 should link the failing workload for root cause: %+v", f)
	}
	for _, f := range r.Findings {
		if len(f.Evidence) == 0 || f.Message == "" || f.Title == "" {
			t.Errorf("%s on %s has no evidence or message", f.Check, f.Resource)
		}
	}
}

func TestDemoNoFalsePositives(t *testing.T) {
	r := demoReport(t, assess.Options{})
	for _, f := range r.Findings {
		switch {
		case f.Resource.Namespace == "kube-system":
			t.Errorf("system namespace assessed by default: %s %s", f.Check, f.Resource)
		case f.Check == "NET-06" || f.Check == "NET-07":
			t.Errorf("cluster DNS is healthy: %s", f.Message)
		case f.Resource.Name == "payments-db" || f.Resource.Name == "checkout-db":
			t.Errorf("Services with ready EndpointSlices are fine: %s %s", f.Check, f.Resource)
		case f.Resource.String() == "Service monitoring/grafana" && f.Check == "NET-05":
			t.Error("internal load balancers are not public")
		case f.Resource.String() == "Deployment legacy/billing-portal" && f.Area == assess.Security:
			t.Errorf("billing-portal is hardened: %s %v", f.Check, f.Evidence)
		case f.Resource.String() == "ClusterRoleBinding cluster-admin":
			t.Error("built-in bindings are not findings")
		case f.Resource.String() == "Ingress application-dev/shop" && (f.Check == "NET-12" || f.Check == "NET-10" || f.Check == "NET-14"):
			t.Errorf("shop: %s %s", f.Check, f.Message)
		}
	}
	if r.Counts.Total() != len(r.Findings) || r.Counts.High == 0 {
		t.Errorf("counts %+v for %d findings", r.Counts, len(r.Findings))
	}
	if len(r.SkippedNamespaces) == 0 || r.SkippedNamespaces[0] != "kube-node-lease" {
		t.Errorf("skipped = %v", r.SkippedNamespaces)
	}
	// Most severe first.
	for i := 1; i < len(r.Findings); i++ {
		if r.Findings[i-1].Severity == assess.Low && r.Findings[i].Severity != assess.Low {
			t.Fatal("findings are not sorted by severity")
		}
	}
}

func TestAreaFilterAndSystem(t *testing.T) {
	r := demoReport(t, assess.Options{Area: assess.Network})
	if len(r.Areas) != 1 || r.Areas[0].Area != assess.Network || r.Areas[0].Checks != 17 {
		t.Errorf("areas = %+v", r.Areas)
	}
	for _, f := range r.Findings {
		if f.Area != assess.Network {
			t.Errorf("non-network finding %s", f.Check)
		}
	}
	all := demoReport(t, assess.Options{IncludeSystem: true})
	if find(all, "SEC-06", "Deployment kube-system/coredns") == nil {
		t.Error("IncludeSystem should assess kube-system workloads")
	}
}

func TestForbiddenListsAreSkipped(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("list", "ingresses", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, "", nil)
	})
	r := run(t, cs, assess.Options{})
	if len(r.Unreadable) != 1 || r.Unreadable[0] != "ingresses" {
		t.Fatalf("unreadable = %v", r.Unreadable)
	}
	for _, c := range r.Checks {
		if c.ID == "NET-08" && c.Skipped == "" {
			t.Error("NET-08 needs ingresses and should be skipped")
		}
		if c.ID == "SEC-01" && c.Skipped != "" {
			t.Error("SEC-01 does not need ingresses")
		}
	}
	// Without kube-dns that is a finding, even on an empty cluster.
	if find(r, "NET-06", "Service kube-system/kube-dns") == nil {
		t.Error("missing cluster DNS should be reported")
	}
}

func TestQuotaFullAndEscalation(t *testing.T) {
	q := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "q"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")},
			Used: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")}}}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "rbac-manager"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"clusterroles"}, Verbs: []string{"bind", "escalate"}}}}
	crb := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "rbac-manager"},
		RoleRef:  rbacv1.RoleRef{Kind: "ClusterRole", Name: "rbac-manager"},
		Subjects: []rbacv1.Subject{{Kind: "User", Name: "bob"}, {Kind: "Group", Name: "system:masters"}}}
	r := run(t, fake.NewSimpleClientset(q, role, crb), assess.Options{})
	if f := find(r, "CFG-06", "ResourceQuota team/q"); f == nil || f.Severity != assess.High {
		t.Errorf("full quota: %+v", f)
	}
	if f := find(r, "RBAC-04", "ClusterRoleBinding rbac-manager"); f == nil || !strings.Contains(f.Message, "escalate, bind") || strings.Contains(f.Message, "system:masters") {
		t.Errorf("escalation: %+v", f)
	}
}

func TestImageTags(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "p"}, Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "a", Image: "registry:5000/team/app"}, {Name: "b", Image: "app:1.2"}, {Name: "c", Image: "app@sha256:abc"}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	r := run(t, cs, assess.Options{Area: assess.Config})
	f := find(r, "CFG-04", "Pod a/p")
	if f == nil || len(f.Evidence) != 1 || !strings.Contains(f.Evidence[0], "registry:5000/team/app") {
		t.Errorf("image tags: %+v", f)
	}
}

func TestDemoFleet(t *testing.T) {
	got := map[string]*assess.Report{}
	for _, m := range demo.Fleet() {
		r, err := assess.Run(context.Background(), inspect.New(m.Clientset, m.Context, "demo"), assess.Options{})
		if err != nil {
			t.Fatal(err)
		}
		got[m.Context] = r
	}
	if r := got["kurix-demo-staging"]; r == nil || len(r.Findings) != 0 {
		t.Errorf("staging is hardened and should pass every check: %+v", r.Findings)
	}
	if r := got["kurix-demo-prod-eu"]; r == nil || find(r, "SEC-01", "Deployment shop/log-shipper") == nil {
		t.Error("prod-eu should report the privileged log shipper")
	}
}

func TestIdleDaemonSetsAndHostNetworkPods(t *testing.T) {
	ds := func(name string, desired int32) *appsv1.DaemonSet {
		yes := true
		return &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "agents", Name: name},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "a", Image: "a:1", SecurityContext: &corev1.SecurityContext{Privileged: &yes}}}}}},
			Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: desired, ObservedGeneration: 1}}
	}
	pod := func(name string, host bool) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "agents", Name: name}, Spec: corev1.PodSpec{HostNetwork: host,
			Containers: []corev1.Container{{Name: "a", Image: "a:1"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	}
	r := run(t, fake.NewSimpleClientset(ds("linux-agent", 2), ds("windows-agent", 0), pod("p1", false), pod("p2", true)), assess.Options{})
	if find(r, "SEC-01", "DaemonSet agents/linux-agent") == nil || find(r, "SEC-01", "DaemonSet agents/windows-agent") != nil {
		t.Error("a DaemonSet that schedules no pods should not be assessed")
	}
	f := find(r, "NET-15", "Namespace agents")
	if f == nil || !strings.Contains(f.Message, "1 pod accepts") || !strings.Contains(strings.Join(f.Evidence, "|"), "1 pod with hostNetwork not counted") {
		t.Errorf("NET-15: %+v", f)
	}
	if f := find(r, "SEC-01", "DaemonSet agents/linux-agent"); f == nil || !strings.HasPrefix(f.Message, "1 container runs") {
		t.Errorf("SEC-01 wording: %+v", f)
	}
}
