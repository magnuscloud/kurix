package inspect

import (
	"context"
	"errors"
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
