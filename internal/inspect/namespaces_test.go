package inspect

import (
	"context"
	"encoding/json"
	"errors"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func nsFixture() []runtime.Object {
	hard := corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")}
	return []runtime.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop", Labels: map[string]string{"team": "a"}}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "empty"}},
		pod("shop", "web-1", corev1.PodRunning, corev1.ContainerStatus{Name: "c", Ready: true}),
		pod("shop", "db-1", corev1.PodPending),
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "db"},
			Spec: appsv1.StatefulSetSpec{Replicas: ptr(int32(2))}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web"},
			Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "web"}, Ports: []corev1.ServicePort{{Port: 80, Protocol: corev1.ProtocolTCP}}}},
		&corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "q"},
			Status: corev1.ResourceQuotaStatus{Hard: hard, Used: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")}}},
	}
}

func TestNamespaces(t *testing.T) {
	in := New(fake.NewSimpleClientset(nsFixture()...), "ctx", "srv")
	list, err := in.Namespaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]NamespaceInfo{}
	for _, n := range list {
		by[n.Name] = n
	}
	shop, ok := by["shop"]
	if !ok || by["empty"].Status != StatusHealthy || by["empty"].Pods != 0 {
		t.Fatalf("unexpected list: %+v", list)
	}
	if shop.Pods != 2 || shop.UnhealthyPods != 1 || shop.Workloads != 1 || shop.UnhealthyWorkloads != 1 || shop.Services != 1 {
		t.Errorf("shop counts: %+v", shop)
	}
	if shop.Status == StatusHealthy || shop.Findings == 0 {
		t.Errorf("shop should be unhealthy with findings: %+v", shop)
	}
}

func TestNamespaceDetail(t *testing.T) {
	in := New(fake.NewSimpleClientset(nsFixture()...), "ctx", "srv")
	d, err := in.Namespace(context.Background(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.PodList) != 2 || len(d.ServiceList) != 1 || len(d.WorkloadList) != 1 || d.Labels["team"] != "a" {
		t.Errorf("detail: %+v", d)
	}
	if len(d.Quotas) != 1 || d.Quotas[0].Status != StatusCritical || d.Quotas[0].Usage[0].Percent != 100 {
		t.Errorf("quota: %+v", d.Quotas)
	}
	if len(d.FindingList) == 0 {
		t.Error("expected scoped health findings")
	}
	if _, err := in.Namespace(context.Background(), "nope"); !errors.Is(err, ErrNamespaceNotFound) {
		t.Errorf("want not found, got %v", err)
	}
}

func TestNamespaceSections(t *testing.T) {
	yes := true
	objs := append(nsFixture(),
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "cfg"}, Data: map[string]string{"A": "12345"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "pw"}, Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"password": []byte("hunter2")}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "data"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "rb"}, RoleRef: rbacv1.RoleRef{Kind: "Role", Name: "r"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "app"}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "crb-here"}, RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "shop", Name: "app"}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "crb-elsewhere"}, RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "other", Name: "app"}}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "ing"}, Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: "a.example.com",
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{Path: "/",
				Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "ghost", Port: networkingv1.ServiceBackendPort{Number: 80}}}}}}}}}}},
	)
	_ = yes
	in := New(fake.NewSimpleClientset(objs...), "ctx", "srv").WithMetrics(func(context.Context, string) ([]PodMetrics, error) {
		return []PodMetrics{{Name: "web-1", Containers: []ContainerMetrics{{Name: "c", CPU: "50m", Memory: "10485760"}}}}, nil
	})
	ctx := context.Background()
	cfg := mustSection[*NamespaceConfig](t, in, "config")
	if len(cfg.ConfigMaps) != 1 || cfg.ConfigMaps[0].Bytes != 5 || len(cfg.Secrets) != 1 || cfg.Secrets[0].Keys[0] != "password" || cfg.Secrets[0].Bytes != 7 {
		t.Errorf("config: %+v", cfg)
	}
	if b, _ := json.Marshal(cfg); strings.Contains(string(b), "hunter2") {
		t.Error("secret value leaked into JSON")
	}
	net := mustSection[*NamespaceNetwork](t, in, "network")
	if len(net.Ingresses) != 1 || len(net.Ingresses[0].Warnings) < 1 {
		t.Errorf("network: %+v", net)
	}
	if st := mustSection[*NamespaceStorage](t, in, "storage"); len(st.Claims) != 1 || st.Claims[0].Status != StatusWarning {
		t.Errorf("storage: %+v", st)
	}
	ac := mustSection[*NamespaceAccess](t, in, "access")
	if len(ac.Bindings) != 2 || ac.Bindings[0].Scope != "cluster" || ac.Bindings[1].Subjects[0] != "ServiceAccount shop/app" {
		t.Errorf("access: %+v", ac.Bindings)
	}
	us := mustSection[*NamespaceUsage](t, in, "usage")
	if !us.Available || len(us.Rows) != 1 || us.Rows[0].CPUMilli != 50 {
		t.Errorf("usage: %+v", us)
	}
	// No metrics API (the fake has no REST client): reported, not an error.
	nm := mustSection[*NamespaceUsage](t, New(fake.NewSimpleClientset(objs...), "c", "s"), "usage")
	if nm.Available || nm.Reason == "" {
		t.Errorf("want unavailable with a reason, got %+v", nm)
	}
	if _, err := in.NamespaceSection(ctx, "shop", "bogus"); !errors.Is(err, ErrUnknownSection) {
		t.Errorf("bogus section: %v", err)
	}
}

func mustSection[T any](t *testing.T, in *Inspector, section string) T {
	t.Helper()
	v, err := in.NamespaceSection(context.Background(), "shop", section)
	if err != nil {
		t.Fatal(section, err)
	}
	return v.(T)
}
