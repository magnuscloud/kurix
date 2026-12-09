// Package live watches the cluster and tells subscribers which kinds of
// resources changed, so the UI can refresh within a second of a change.
//
// It uses client-go shared informers (LIST once, then WATCH), so it is
// read-only and needs only the get/list/watch verbs Kurix already requires.
package live

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// Resource kinds reported in a Change.
const (
	KindNodes       = "nodes"
	KindPods        = "pods"
	KindDeployments = "deployments"
	KindEvents      = "events"
	KindJobs        = "jobs" // Jobs and CronJobs
	KindVolumes     = "volumes"
)

// Change lists the kinds that changed since the previous notification.
type Change struct {
	Kinds []string `json:"kinds"`
}

// Hub fans change notifications out to subscribers.
type Hub struct {
	debounce time.Duration
	log      *slog.Logger

	mu      sync.Mutex
	subs    map[chan Change]struct{}
	pending map[string]bool
	timer   *time.Timer
	last    time.Time // last flush
}

// Start begins watching the cluster until ctx is cancelled. Changes are
// batched for the debounce window so a burst (e.g. a rollout) produces one
// notification instead of hundreds.
func Start(ctx context.Context, cs kubernetes.Interface, log *slog.Logger) *Hub {
	h := New(log)
	h.Watch(ctx, cs)
	return h
}

// New returns a Hub with the default debounce that is not watching a
// cluster yet. Call Watch for each cluster Kurix connects to; subscribers
// stay subscribed across cluster switches.
func New(log *slog.Logger) *Hub { return newHub(100*time.Millisecond, log) }

// minGap spaces notifications during a burst (a rollout), so clients
// refetch at most a few times a second while a single change still
// arrives about 100 ms after it happened.
const minGap = 400 * time.Millisecond

// Watch feeds the hub from a cluster's informers until ctx is cancelled.
func (h *Hub) Watch(ctx context.Context, cs kubernetes.Interface) {
	f := informers.NewSharedInformerFactory(cs, 0)
	h.Attach(f, nil)
	f.Start(ctx.Done())
}

// Attach registers change handlers on f's informers (call before
// f.Start). When active is not nil, changes are only reported while it
// returns true, so informers of clusters kept warm in the background stay
// quiet.
func (h *Hub) Attach(f informers.SharedInformerFactory, active func() bool) {
	mark := func(kind string) {
		if active == nil || active() {
			h.mark(kind)
		}
	}
	watch := func(inf cache.SharedIndexInformer, kind string) {
		_, _ = inf.AddEventHandler(cache.ResourceEventHandlerDetailedFuncs{
			AddFunc: func(_ any, initialList bool) {
				if !initialList {
					mark(kind)
				}
			},
			UpdateFunc: func(oldObj, newObj any) {
				if resourceVersion(oldObj) != resourceVersion(newObj) {
					mark(kind)
				}
			},
			DeleteFunc: func(any) { mark(kind) },
		})
	}
	watch(f.Core().V1().Nodes().Informer(), KindNodes)
	watch(f.Core().V1().Pods().Informer(), KindPods)
	watch(f.Apps().V1().Deployments().Informer(), KindDeployments)
	watch(f.Core().V1().Events().Informer(), KindEvents)
	watch(f.Batch().V1().Jobs().Informer(), KindJobs)
	watch(f.Batch().V1().CronJobs().Informer(), KindJobs)
	watch(f.Core().V1().PersistentVolumeClaims().Informer(), KindVolumes)
}

// AllKinds are every kind the hub reports; notify them all after a switch
// to another cluster so every view reloads.
var AllKinds = []string{KindDeployments, KindEvents, KindJobs, KindNodes, KindPods, KindVolumes}

// NewHub returns a Hub that is not attached to a cluster; call Notify to
// publish changes. Useful in tests.
func NewHub(debounce time.Duration) *Hub { return newHub(debounce, nil) }

// Notify records that the given kinds changed.
func (h *Hub) Notify(kinds ...string) {
	for _, k := range kinds {
		h.mark(k)
	}
}

func newHub(debounce time.Duration, log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{debounce: debounce, log: log, subs: map[chan Change]struct{}{}, pending: map[string]bool{}}
}

// Subscribe returns a channel of changes and a function to unsubscribe.
func (h *Hub) Subscribe() (<-chan Change, func()) {
	ch := make(chan Change, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *Hub) mark(kind string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending[kind] = true
	if h.timer == nil {
		wait := h.debounce
		if gap := minGap - time.Since(h.last); gap > wait && !h.last.IsZero() && h.debounce < minGap {
			wait = gap
		}
		h.timer = time.AfterFunc(wait, h.flush)
	}
}

func (h *Hub) flush() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.timer = nil
	h.last = time.Now()
	c := Change{Kinds: make([]string, 0, len(h.pending))}
	for k := range h.pending {
		c.Kinds = append(c.Kinds, k)
	}
	sort.Strings(c.Kinds)
	h.pending = map[string]bool{}
	for ch := range h.subs {
		select {
		case ch <- c:
		default:
			// A slow client misses this one; its periodic refresh catches up.
			h.log.Info("live: dropped change for slow subscriber")
		}
	}
}

func resourceVersion(obj any) string {
	if o, ok := obj.(interface{ GetResourceVersion() string }); ok {
		return o.GetResourceVersion()
	}
	return ""
}
