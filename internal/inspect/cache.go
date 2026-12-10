package inspect

import (
	"context"
	"errors"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/pager"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	appslisters "k8s.io/client-go/listers/apps/v1"
	batchlisters "k8s.io/client-go/listers/batch/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

// cached reads from shared informers (a local copy kept current by WATCH),
// so views answer in microseconds instead of a round trip to the API
// server. Until an informer has finished its first LIST, reads go to the
// API server as before.
type cached struct {
	nodes  corelisters.NodeLister
	pods   corelisters.PodLister
	deps   appslisters.DeploymentLister
	events corelisters.EventLister
	jobs   batchlisters.JobLister
	crons  batchlisters.CronJobLister
	pvcs   corelisters.PersistentVolumeClaimLister
	synced map[string]cache.InformerSynced
}

// UseInformers makes the inspector read from f's informers once they have
// synced. Call it before f.Start. It returns the inspector for chaining.
func (in *Inspector) UseInformers(f informers.SharedInformerFactory) *Inspector {
	n, p := f.Core().V1().Nodes(), f.Core().V1().Pods()
	d, e := f.Apps().V1().Deployments(), f.Core().V1().Events()
	j, cj, pvc := f.Batch().V1().Jobs(), f.Batch().V1().CronJobs(), f.Core().V1().PersistentVolumeClaims()
	in.cache = &cached{
		nodes: n.Lister(), pods: p.Lister(), deps: d.Lister(), events: e.Lister(),
		jobs: j.Lister(), crons: cj.Lister(), pvcs: pvc.Lister(),
		synced: map[string]cache.InformerSynced{
			"nodes": n.Informer().HasSynced, "pods": p.Informer().HasSynced,
			"deployments": d.Informer().HasSynced, "events": e.Informer().HasSynced,
			"jobs": j.Informer().HasSynced, "cronjobs": cj.Informer().HasSynced, "pvcs": pvc.Informer().HasSynced,
		},
	}
	return in
}

func (in *Inspector) fromCache(kind string) bool {
	if in.cache == nil {
		return false
	}
	f := in.cache.synced[kind]
	if f() {
		return true
	}
	// The informer is still doing its first LIST. Wait for it instead of
	// starting a second, competing LIST of the same objects: over an SSM
	// tunnel two of them slow each other until both fail.
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// pageSize bounds each direct LIST response, so no single reply is large
// enough to stall or break a stream on a slow connection.
const pageSize = 500

func (in *Inspector) listNodes(ctx context.Context) ([]corev1.Node, error) {
	if in.fromCache("nodes") {
		l, err := in.cache.nodes.List(labels.Everything())
		return derefAll(l), err
	}
	if in.cache != nil {
		return nil, errLoading("nodes")
	}
	r, err := in.cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

func (in *Inspector) listPods(ctx context.Context, ns string) ([]corev1.Pod, error) {
	if in.fromCache("pods") {
		if ns == "" {
			l, err := in.cache.pods.List(labels.Everything())
			return derefAll(l), err
		}
		l, err := in.cache.pods.Pods(ns).List(labels.Everything())
		return derefAll(l), err
	}
	if ns == "" && in.cache != nil {
		// The pod informer is still on its first LIST (retrying with
		// backoff). A second, paged cluster-wide LIST would compete with it
		// through the tunnel and time out, so wait for the informer.
		return nil, errLoading("pods")
	}
	var out []corev1.Pod
	err := pager.New(func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
		return in.cs.CoreV1().Pods(ns).List(ctx, o)
	}).EachListItem(ctx, metav1.ListOptions{Limit: pageSize}, func(o runtime.Object) error {
		out = append(out, *o.(*corev1.Pod))
		return nil
	})
	return out, err
}

func (in *Inspector) listDeployments(ctx context.Context, ns string) ([]appsv1.Deployment, error) {
	if in.fromCache("deployments") {
		if ns == "" {
			l, err := in.cache.deps.List(labels.Everything())
			return derefAll(l), err
		}
		l, err := in.cache.deps.Deployments(ns).List(labels.Everything())
		return derefAll(l), err
	}
	if ns == "" && in.cache != nil {
		return nil, errLoading("deployments")
	}
	var out []appsv1.Deployment
	err := pager.New(func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
		return in.cs.AppsV1().Deployments(ns).List(ctx, o)
	}).EachListItem(ctx, metav1.ListOptions{Limit: pageSize}, func(o runtime.Object) error {
		out = append(out, *o.(*appsv1.Deployment))
		return nil
	})
	return out, err
}

func (in *Inspector) listEvents(ctx context.Context, ns string, warningOnly bool) ([]corev1.Event, error) {
	// The events informer only holds Warning events (see WarningEventInformer):
	// the full event set of a busy cluster is too large to load over a tunnel.
	// Views of every event type list directly instead.
	if warningOnly && in.fromCache("events") {
		var l []*corev1.Event
		var err error
		if ns == "" {
			l, err = in.cache.events.List(labels.Everything())
		} else {
			l, err = in.cache.events.Events(ns).List(labels.Everything())
		}
		return derefAll(l), err
	}
	if warningOnly && in.cache != nil {
		// The events informer is still on its first LIST. A second, paged
		// LIST with a field selector forces a slow scan on the API server
		// and was the one thing still timing out over the tunnel, so wait
		// for the informer instead (the page shows saved data meanwhile).
		return nil, errors.New("events are still loading from the cluster; try again in a moment")
	}
	opts := metav1.ListOptions{}
	if warningOnly {
		opts.FieldSelector = "type=" + corev1.EventTypeWarning
	}
	if in.cache != nil {
		// A tunnelled cluster: one request answered from the API server's own
		// cache (resourceVersion 0 ignores paging), not a scan through etcd.
		opts.ResourceVersion = "0"
		r, err := in.cs.CoreV1().Events(ns).List(ctx, opts)
		if err != nil {
			return nil, err
		}
		return r.Items, nil
	}
	opts.Limit = pageSize
	var out []corev1.Event
	err := pager.New(func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
		return in.cs.CoreV1().Events(ns).List(ctx, o)
	}).EachListItem(ctx, opts, func(o runtime.Object) error {
		out = append(out, *o.(*corev1.Event))
		return nil
	})
	return out, err
}

func (in *Inspector) listJobs(ctx context.Context) ([]batchv1.Job, error) {
	if in.fromCache("jobs") {
		l, err := in.cache.jobs.List(labels.Everything())
		return derefAll(l), err
	}
	r, err := in.cs.BatchV1().Jobs("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

func (in *Inspector) listCronJobs(ctx context.Context) ([]batchv1.CronJob, error) {
	if in.fromCache("cronjobs") {
		l, err := in.cache.crons.List(labels.Everything())
		return derefAll(l), err
	}
	r, err := in.cs.BatchV1().CronJobs("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

func (in *Inspector) listPVCs(ctx context.Context) ([]corev1.PersistentVolumeClaim, error) {
	if in.fromCache("pvcs") {
		l, err := in.cache.pvcs.List(labels.Everything())
		return derefAll(l), err
	}
	r, err := in.cs.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return r.Items, nil
}

// derefAll copies listed objects; the converters only read them, but the
// cache's objects must never be handed out for mutation.
func derefAll[T any](l []*T) []T {
	out := make([]T, len(l))
	for i, p := range l {
		out[i] = *p
	}
	return out
}

// version is the API server's version, fetched once.
type versionOnce struct {
	mu sync.Mutex
	v  string
}

func (in *Inspector) serverVersion() string {
	in.ver.mu.Lock()
	defer in.ver.mu.Unlock()
	if in.ver.v == "" {
		if v, err := in.cs.Discovery().ServerVersion(); err == nil {
			in.ver.v = v.GitVersion
		}
	}
	return in.ver.v
}

// CacheSynced reports whether every informer has finished its first LIST.
func (in *Inspector) CacheSynced() bool {
	if in.cache == nil {
		return false
	}
	for _, f := range in.cache.synced {
		if !f() {
			return false
		}
	}
	return true
}

// WarningEventInformer registers an events informer on f that lists and
// watches only Warning events, the first LIST answered from the API server's
// cache. Call it before UseInformers.
func WarningEventInformer(f informers.SharedInformerFactory) {
	f.InformerFor(&corev1.Event{}, func(cs kubernetes.Interface, resync time.Duration) cache.SharedIndexInformer {
		return coreinformers.NewFilteredEventInformer(cs, metav1.NamespaceAll, resync,
			cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc},
			func(o *metav1.ListOptions) {
				o.FieldSelector = "type=" + corev1.EventTypeWarning
				if !o.Watch {
					o.ResourceVersion = "0"
				}
			})
	})
}

func errLoading(what string) error {
	return errors.New(what + " are still loading from the cluster; try again in a moment")
}
