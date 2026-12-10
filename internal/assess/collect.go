package assess

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// snapshot is everything the checks read, listed once.
type snapshot struct {
	namespaces      []corev1.Namespace
	pods            []corev1.Pod
	services        []corev1.Service
	slices          []discoveryv1.EndpointSlice
	events          []corev1.Event
	ingresses       []networkingv1.Ingress
	ingressClasses  []networkingv1.IngressClass
	policies        []networkingv1.NetworkPolicy
	deployments     []appsv1.Deployment
	statefulSets    []appsv1.StatefulSet
	daemonSets      []appsv1.DaemonSet
	replicaSets     []appsv1.ReplicaSet
	jobs            []batchv1.Job
	cronJobs        []batchv1.CronJob
	quotas          []corev1.ResourceQuota
	limitRanges     []corev1.LimitRange
	clusterRoles    []rbacv1.ClusterRole
	clusterBindings []rbacv1.ClusterRoleBinding
	roles           []rbacv1.Role
	roleBindings    []rbacv1.RoleBinding

	unreadable []string
	// readable reports whether a kind was listed successfully.
	readable map[string]bool
}

// lists returns the LIST calls each area needs.
func lists(cs kubernetes.Interface, s *snapshot, area Area) []listCall {
	// ResourceVersion "0" lets the API server answer from its own watch cache:
	// much cheaper than a consistent read from etcd, and nothing here needs one.
	all := metav1.ListOptions{ResourceVersion: "0"}
	core, apps, batch, netv1, rbac := cs.CoreV1(), cs.AppsV1(), cs.BatchV1(), cs.NetworkingV1(), cs.RbacV1()
	calls := []listCall{
		{"namespaces", nil, func(ctx context.Context) error {
			l, err := core.Namespaces().List(ctx, all)
			if err == nil {
				s.namespaces = l.Items
			}
			return err
		}},
		{"pods", nil, func(ctx context.Context) error {
			l, err := core.Pods("").List(ctx, all)
			if err == nil {
				s.pods = l.Items
			}
			return err
		}},
		{"services", []Area{Network, Config}, func(ctx context.Context) error {
			l, err := core.Services("").List(ctx, all)
			if err == nil {
				s.services = l.Items
			}
			return err
		}},
		{"endpointslices", []Area{Network}, func(ctx context.Context) error {
			l, err := cs.DiscoveryV1().EndpointSlices("").List(ctx, all)
			if err == nil {
				s.slices = l.Items
			}
			return err
		}},
		{"events", []Area{Network}, func(ctx context.Context) error {
			l, err := core.Events("").List(ctx, metav1.ListOptions{FieldSelector: "type=" + corev1.EventTypeWarning, ResourceVersion: "0"})
			if err == nil {
				s.events = l.Items
			}
			return err
		}},
		{"ingresses", []Area{Network}, func(ctx context.Context) error {
			l, err := netv1.Ingresses("").List(ctx, all)
			if err == nil {
				s.ingresses = l.Items
			}
			return err
		}},
		{"ingressclasses", []Area{Network}, func(ctx context.Context) error {
			l, err := netv1.IngressClasses().List(ctx, all)
			if err == nil {
				s.ingressClasses = l.Items
			}
			return err
		}},
		{"networkpolicies", []Area{Network}, func(ctx context.Context) error {
			l, err := netv1.NetworkPolicies("").List(ctx, all)
			if err == nil {
				s.policies = l.Items
			}
			return err
		}},
		{"deployments", []Area{Security, Config, Network}, func(ctx context.Context) error {
			l, err := apps.Deployments("").List(ctx, all)
			if err == nil {
				s.deployments = l.Items
			}
			return err
		}},
		{"statefulsets", []Area{Security, Config, Network}, func(ctx context.Context) error {
			l, err := apps.StatefulSets("").List(ctx, all)
			if err == nil {
				s.statefulSets = l.Items
			}
			return err
		}},
		{"daemonsets", []Area{Security, Config, Network}, func(ctx context.Context) error {
			l, err := apps.DaemonSets("").List(ctx, all)
			if err == nil {
				s.daemonSets = l.Items
			}
			return err
		}},
		{"replicasets", []Area{Security, Config, Network}, func(ctx context.Context) error {
			l, err := apps.ReplicaSets("").List(ctx, all)
			if err == nil {
				s.replicaSets = l.Items
			}
			return err
		}},
		{"jobs", []Area{Security, Config}, func(ctx context.Context) error {
			l, err := batch.Jobs("").List(ctx, all)
			if err == nil {
				s.jobs = l.Items
			}
			return err
		}},
		{"cronjobs", []Area{Security, Config}, func(ctx context.Context) error {
			l, err := batch.CronJobs("").List(ctx, all)
			if err == nil {
				s.cronJobs = l.Items
			}
			return err
		}},
		{"resourcequotas", []Area{Config}, func(ctx context.Context) error {
			l, err := core.ResourceQuotas("").List(ctx, all)
			if err == nil {
				s.quotas = l.Items
			}
			return err
		}},
		{"limitranges", []Area{Config}, func(ctx context.Context) error {
			l, err := core.LimitRanges("").List(ctx, all)
			if err == nil {
				s.limitRanges = l.Items
			}
			return err
		}},
		{"clusterroles", []Area{Security}, func(ctx context.Context) error {
			l, err := rbac.ClusterRoles().List(ctx, all)
			if err == nil {
				s.clusterRoles = l.Items
			}
			return err
		}},
		{"clusterrolebindings", []Area{Security}, func(ctx context.Context) error {
			l, err := rbac.ClusterRoleBindings().List(ctx, all)
			if err == nil {
				s.clusterBindings = l.Items
			}
			return err
		}},
		{"roles", []Area{Security}, func(ctx context.Context) error {
			l, err := rbac.Roles("").List(ctx, all)
			if err == nil {
				s.roles = l.Items
			}
			return err
		}},
		{"rolebindings", []Area{Security}, func(ctx context.Context) error {
			l, err := rbac.RoleBindings("").List(ctx, all)
			if err == nil {
				s.roleBindings = l.Items
			}
			return err
		}},
	}
	if area == "" {
		return calls
	}
	var out []listCall
	for _, c := range calls {
		if c.areas == nil {
			out = append(out, c)
			continue
		}
		for _, a := range c.areas {
			if a == area {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

type listCall struct {
	what  string
	areas []Area // nil: every area
	run   func(context.Context) error
}

// collect lists everything in parallel (at most 3 at a time: over an SSM tunnel more only slow each other down). A
// permission error marks the kind unreadable; any other error fails.
func collect(ctx context.Context, cs kubernetes.Interface, area Area) (*snapshot, error) {
	s := &snapshot{readable: map[string]bool{}}
	calls := lists(cs, s, area)
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
		sem  = make(chan struct{}, 3)
	)
	denied := 0
	for _, c := range calls {
		wg.Add(1)
		go func(c listCall) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			err := c.run(ctx)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				s.readable[c.what] = true
			case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
				s.unreadable = append(s.unreadable, c.what)
				denied++
			case apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err):
				// The API is not served by this cluster (old version).
				s.unreadable = append(s.unreadable, c.what)
			default:
				errs = append(errs, fmt.Errorf("listing %s: %w", c.what, err))
			}
		}(c)
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, errs[0]
	}
	if denied == len(calls) {
		return nil, fmt.Errorf("no permission to read the cluster")
	}
	sort.Strings(s.unreadable)
	// Workload checks need the workload controllers.
	if !s.readable["deployments"] && !s.readable["pods"] {
		s.unreadable = append(s.unreadable, "workloads")
	}
	return s, nil
}

// systemNamespace reports whether a namespace belongs to the platform
// rather than to applications.
func systemNamespace(ns string) bool {
	return strings.HasPrefix(ns, "kube-") || strings.HasSuffix(ns, "-system") || ns == "gatekeeper-system" || ns == "tigera-operator"
}
