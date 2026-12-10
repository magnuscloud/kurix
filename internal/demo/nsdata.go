package demo

import (
	"context"
	"fmt"
	"hash/fnv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// nsObjects adds what the namespace tabs show beyond the sample workloads:
// ConfigMaps, and a bound and a pending PersistentVolumeClaim.
func nsObjects() []runtime.Object {
	cm := func(ns, name string, kv map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Data: kv}
	}
	class := "gp3"
	claim := func(ns, name, vol string, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
		c := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class, VolumeName: vol,
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")}}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: phase},
		}
		if phase == corev1.ClaimBound {
			c.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")}
		}
		return c
	}
	return []runtime.Object{
		cm("application-dev", "frontend-config", map[string]string{"API_URL": "http://orders-api", "FEATURE_FLAGS": "checkout-v2=on"}),
		cm("application-dev", "orders-api-config", map[string]string{"application.yaml": "server:\n  port: 8080\n", "LOG_LEVEL": "info"}),
		cm("application-dev", "kube-root-ca.crt", map[string]string{"ca.crt": "demo-placeholder"}),
		claim("application-dev", "payments-db-data", "pvc-7a1f0c52", corev1.ClaimBound),
		claim("analytics", "spark-scratch", "", corev1.ClaimPending),
		&corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pvc-7a1f0c52"},
			Spec: corev1.PersistentVolumeSpec{PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimDelete,
				PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs.csi.aws.com", VolumeHandle: "vol-0demo"}}}},
	}
}

// Metrics is the demo cluster's pod usage: steady, derived from each pod's
// name, with the OOM-prone worker close to its memory limit.
func Metrics(cs kubernetes.Interface) inspect.MetricsFunc {
	return func(ctx context.Context, ns string) ([]inspect.PodMetrics, error) {
		pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		var out []inspect.PodMetrics
		for _, p := range pods.Items {
			if p.Status.Phase != corev1.PodRunning {
				continue
			}
			pm := inspect.PodMetrics{Name: p.Name}
			for _, c := range p.Spec.Containers {
				h := fnv.New32a()
				_, _ = h.Write([]byte(p.Name + c.Name))
				n := int64(h.Sum32() % 100)
				cpu := 20 + n*3
				mem := (64 + n*2) << 20
				if lim := c.Resources.Limits.Memory().Value(); lim > 0 && p.Labels["app"] == "notification-worker" {
					mem = lim * 94 / 100
				} else if req := c.Resources.Requests.Memory().Value(); req > 0 {
					mem = req * (60 + n/3) / 100
				}
				pm.Containers = append(pm.Containers, inspect.ContainerMetrics{Name: c.Name, CPU: fmt.Sprintf("%dm", cpu), Memory: fmt.Sprintf("%d", mem)})
			}
			out = append(out, pm)
		}
		return out, nil
	}
}
