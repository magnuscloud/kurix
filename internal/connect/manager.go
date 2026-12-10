// Package connect keeps track of which cluster Kurix is connected to. It
// switches kubeconfig contexts at runtime and opens the SSM tunnel that a
// private EKS cluster configured by `kurix aws configure` needs.
package connect

import (
	"context"
	"errors"
	"fmt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/informers"

	"github.com/magnuscloud/kurix/internal/fleet"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/live"
	"github.com/magnuscloud/kurix/internal/onboard"
	"github.com/magnuscloud/kurix/internal/rca"
)

// Manager holds the current connection. It implements the API's Inspector
// by delegating to the connected cluster, so a context switch needs no
// server restart.
//
// Recently used clusters are kept warm: their clients, informer caches and
// SSM tunnels stay open (up to KeepWarm), so switching back is instant.
type Manager struct {
	checkMu  sync.Mutex // guards checkMap
	checkMap map[string]ClusterCheck

	keepAliveOnce sync.Once
	assessC       assessCache
	informersBusy atomic.Bool
	activeScan    atomic.Bool

	opts  kube.Options
	paths onboard.Paths
	log   *slog.Logger

	// KeepWarm is how many clusters stay connected (default 3).
	KeepWarm int
	// Informers makes views read from informer caches kept current by
	// WATCH (for the long-running server; one-shot CLI commands skip it).
	Informers bool

	// switching serialises Use and tunnel restarts, which can take a while;
	// mu guards the fields and is only held briefly, so requests to the
	// current cluster keep flowing during a switch.
	switching sync.Mutex
	mu        sync.RWMutex
	conns     map[string]*conn
	active    *conn
	err       error
	// connecting is the context Use is opening right now, for the UI.
	connecting string

	live *live.Hub // optional; fed from the active cluster

	// The multi-cluster view's last results, by context.
	fleetMu       sync.Mutex
	fleetCache    map[string]fleet.Cluster
	fleetScanning bool
}

// conn is one connected cluster.
type conn struct {
	name     string
	insp     *inspect.Inspector
	tunnel   *onboard.Tunnel
	cluster  *onboard.Cluster // set when the context came from Kurix's AWS setup
	stop     context.CancelFunc
	lastUsed time.Time
	// pinned: kept connected for good (the person's saved clusters), outside
	// the KeepWarm limit.
	pinned    bool
	clientset kubernetes.Interface
	// Tunnel upkeep (see keepAlive).
	lastPing time.Time
	failures int
	nextTry  time.Time
}

func (c *conn) close() {
	if c.stop != nil {
		c.stop()
	}
	if c.tunnel != nil {
		c.tunnel.Stop()
	}
}

// WithLive makes the manager feed hub from whichever cluster is active, so
// live updates follow context switches.
func (m *Manager) WithLive(hub *live.Hub) *Manager {
	m.live = hub
	return m
}

// New returns a Manager that is not connected yet. opts.Extra gets Kurix's
// own kubeconfig added.
func New(opts kube.Options, paths onboard.Paths, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	if opts.Kubeconfig == "" && paths.Kubeconfig != "" {
		opts.Extra = append(opts.Extra, paths.Kubeconfig)
	}
	return &Manager{opts: opts, paths: paths, log: log, KeepWarm: 3, conns: map[string]*conn{}, err: errors.New("not connected yet")}
}

// ContextInfo is a context with what Kurix knows about it.
type ContextInfo struct {
	kube.Context
	Source  string `json:"source"`            // "aws" when Kurix configured it, else "kubeconfig"
	Access  string `json:"access,omitempty"`  // direct or ssm
	Account string `json:"account,omitempty"` // AWS account name
	Region  string `json:"region,omitempty"`
	Bastion string `json:"bastion,omitempty"`
	Active  bool   `json:"active"` // the context Kurix is connected to now
	Warm    bool   `json:"warm"`   // connected in the background; switching is instant
}

// Contexts lists every context Kurix can switch to.
func (m *Manager) Contexts() ([]ContextInfo, error) {
	list, _, err := kube.Contexts(m.opts)
	if err != nil {
		return nil, err
	}
	st, _ := onboard.LoadState(m.paths)
	m.mu.RLock()
	active := ""
	if m.active != nil {
		active = m.active.name
	}
	warm := map[string]bool{}
	for n := range m.conns {
		warm[n] = true
	}
	m.mu.RUnlock()
	out := make([]ContextInfo, 0, len(list))
	for _, c := range list {
		ci := ContextInfo{Context: c, Source: "kubeconfig", Active: c.Name == active, Warm: warm[c.Name]}
		if st != nil {
			if cl := st.ClusterByContext(c.Name); cl != nil {
				ci.Source, ci.Access, ci.Account, ci.Region, ci.Bastion = "aws", cl.Access, cl.AccountName, cl.Region, cl.Bastion
			}
		}
		out = append(out, ci)
	}
	return out, nil
}

// Use connects to a context ("" means the kubeconfig's current context),
// opening its SSM tunnel first if it has one. A cluster that is still warm
// is switched to at once. On failure the previous connection is kept.
func (m *Manager) Use(ctx context.Context, name string) error {
	opts := m.opts
	opts.Context = name
	if name == "" {
		if _, current, err := kube.Contexts(opts); err == nil {
			name = current
			opts.Context = current
		}
	}

	m.switching.Lock()
	defer m.switching.Unlock()
	m.mu.Lock()
	m.connecting = name
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.connecting = ""
		m.mu.Unlock()
	}()

	m.mu.RLock()
	existing := m.conns[name]
	m.mu.RUnlock()
	if existing != nil {
		if existing.tunnel == nil || tunnelAlive(existing.tunnel) {
			m.startInformers(existing) // a cluster opened in the background has none yet
			m.activate(existing)
			return nil
		}
		m.drop(existing) // its tunnel died; reconnect from scratch
	}

	var cluster *onboard.Cluster
	if name != "" {
		if st, err := onboard.LoadState(m.paths); err == nil {
			if c := st.ClusterByContext(name); c != nil {
				cc := *c
				cluster = &cc
			}
		}
	}

	var tunnel *onboard.Tunnel
	if cluster != nil && cluster.Access == onboard.AccessSSM {
		m.log.Debug("opening SSM tunnel", "context", name, "bastion", cluster.Bastion, "port", cluster.LocalPort)
		t, err := onboard.StartTunnelAuto(ctx, m.paths, *cluster)
		if err != nil {
			m.noteFailure(err)
			return err
		}
		tunnel = t
		if t.Bastion != "" && t.Bastion != cluster.Bastion {
			m.log.Info("tunnel opened through another bastion", "context", name, "bastion", t.Bastion)
			m.rememberBastion(cluster.ID, t.Bastion)
			cluster.Bastion = t.Bastion
		}
	}

	c, err := kube.New(opts)
	if err == nil {
		err = probe(ctx, c)
	}
	if err != nil {
		tunnel.Stop()
		err = m.explainFor(name, err)
		m.noteFailure(err)
		return err
	}
	cn := &conn{name: c.ContextName, insp: c.Inspector(), tunnel: tunnel, cluster: cluster, clientset: c.Clientset}
	m.startInformers(cn)
	m.mu.Lock()
	m.conns[cn.name] = cn
	if name != "" && name != cn.name {
		m.conns[name] = cn
	}
	m.mu.Unlock()
	m.activate(cn)
	m.evict()
	return nil
}

func (m *Manager) isActive(c *conn) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active == c
}

func (m *Manager) activate(c *conn) {
	m.mu.Lock()
	changed := m.active != c
	m.active = c
	c.lastUsed = time.Now()
	m.err = nil
	m.mu.Unlock()
	if changed && m.live != nil {
		m.live.Notify(live.AllKinds...)
	}
	if changed {
		m.prewarmAssess()
	}
}

// drop closes a connection and forgets it.
func (m *Manager) drop(c *conn) {
	m.mu.Lock()
	for k, v := range m.conns {
		if v == c {
			delete(m.conns, k)
		}
	}
	if m.active == c {
		m.active = nil
	}
	m.mu.Unlock()
	c.close()
}

// evict closes the least recently used clusters beyond KeepWarm.
func (m *Manager) evict() {
	keep := m.KeepWarm
	if keep < 1 {
		keep = 1
	}
	for {
		m.mu.RLock()
		uniq := map[*conn]bool{}
		for _, c := range m.conns {
			if !c.pinned {
				uniq[c] = true
			}
		}
		var oldest *conn
		for c := range uniq {
			if c != m.active && (oldest == nil || c.lastUsed.Before(oldest.lastUsed)) {
				oldest = c
			}
		}
		n := len(uniq)
		m.mu.RUnlock()
		if n <= keep || oldest == nil {
			return
		}
		m.drop(oldest)
	}
}

func (m *Manager) noteFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil {
		m.err = err
	}
}

// probe checks that the API server answers and accepts our credentials.
func probe(ctx context.Context, c *kube.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Clientset.Discovery().ServerVersion()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("connecting to %s: %w", c.ContextName, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("connecting to %s: no answer from %s within 25s", c.ContextName, c.Host)
	}
}

func tunnelAlive(t *onboard.Tunnel) bool {
	if t.Done() == nil {
		return true
	}
	select {
	case <-t.Done():
		return false
	default:
		return true
	}
}

// Current returns the connected inspector, or an error saying why there is
// none. It reopens a tunnel that dropped.
func (m *Manager) Current() (*inspect.Inspector, error) {
	m.mu.RLock()
	c, err := m.active, m.err
	m.mu.RUnlock()
	if c == nil {
		return nil, &inspect.ErrNotConnected{Reason: err}
	}
	if c.tunnel != nil && c.cluster != nil && !tunnelAlive(c.tunnel) {
		m.switching.Lock()
		defer m.switching.Unlock()
		if !tunnelAlive(c.tunnel) {
			m.log.Warn("SSM tunnel closed; reopening", "context", c.name, "output", c.tunnel.Output())
			nt, terr := onboard.StartTunnelAuto(context.Background(), m.paths, *c.cluster)
			if terr != nil {
				return nil, fmt.Errorf("the SSM tunnel to %s closed and could not be reopened: %w", c.name, terr)
			}
			m.mu.Lock()
			c.tunnel = nt
			m.mu.Unlock()
		}
	}
	return c.insp, nil
}

// ContextName is the connected context, or "".
func (m *Manager) ContextName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil {
		return ""
	}
	return m.active.name
}

// Connecting is the context being connected to right now, or "".
func (m *Manager) Connecting() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.connecting
}

// ConnectionError says why Kurix is not connected, or nil when it is.
func (m *Manager) ConnectionError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active != nil {
		return nil
	}
	return m.err
}

// Close closes every connection, informer and tunnel this process opened.
func (m *Manager) Close() {
	m.mu.Lock()
	uniq := map[*conn]bool{}
	for _, c := range m.conns {
		uniq[c] = true
	}
	m.conns = map[string]*conn{}
	m.active = nil
	m.mu.Unlock()
	for c := range uniq {
		c.close()
	}
}

// The api.Inspector methods.

func (m *Manager) Health(ctx context.Context) (*inspect.ClusterHealth, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Health(ctx)
}

func (m *Manager) Nodes(ctx context.Context) ([]inspect.NodeInfo, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Nodes(ctx)
}

func (m *Manager) Pods(ctx context.Context, ns string) ([]inspect.PodInfo, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Pods(ctx, ns)
}

func (m *Manager) Deployments(ctx context.Context, ns string) ([]inspect.DeploymentInfo, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Deployments(ctx, ns)
}

func (m *Manager) Events(ctx context.Context, f inspect.EventFilter) ([]inspect.EventInfo, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Events(ctx, f)
}

// Namespaces lists the current cluster's namespaces (read-only).
func (m *Manager) Namespaces(ctx context.Context) ([]inspect.NamespaceInfo, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Namespaces(ctx)
}

// Namespace describes one namespace of the current cluster (read-only).
func (m *Manager) Namespace(ctx context.Context, name string) (*inspect.NamespaceDetail, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.Namespace(ctx, name)
}

// NamespaceSection returns one tab of a namespace's detail (read-only).
func (m *Manager) NamespaceSection(ctx context.Context, name, section string) (any, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return in.NamespaceSection(ctx, name, section)
}

// Diagnose finds the probable root cause of a failing workload on the
// current cluster (read-only).
func (m *Manager) Diagnose(ctx context.Context, t rca.Target) (*rca.Report, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return rca.Engine{Inspector: in}.Diagnose(ctx, t)
}

// DiagnoseAll diagnoses the workloads behind the health findings.
func (m *Manager) DiagnoseAll(ctx context.Context, h *inspect.ClusterHealth, max int) []*rca.Report {
	in, err := m.Current()
	if err != nil {
		return nil
	}
	return rca.Engine{Inspector: in}.DiagnoseAll(ctx, h, max)
}

// rememberBastion saves the bastion a tunnel worked through, so the next
// connection goes straight to it.
func (m *Manager) rememberBastion(clusterID, bastion string) {
	st, err := onboard.LoadState(m.paths)
	if err != nil {
		return
	}
	for i := range st.Clusters {
		if st.Clusters[i].ID == clusterID {
			st.Clusters[i].Bastion = bastion
			_ = onboard.SaveState(m.paths, st)
			return
		}
	}
}

// startInformers makes the connection's views read from WATCH-fed caches,
// once (clusters opened in the background start them when first used).
func (m *Manager) startInformers(cn *conn) {
	if !m.Informers || cn.stop != nil || cn.clientset == nil {
		return
	}
	// Initial LISTs are answered from the API server's watch cache
	// (resourceVersion 0): far cheaper than the consistent read that pages
	// through etcd, which is what timed out on large event lists. The WATCH
	// that follows keeps the cache current.
	f := informers.NewSharedInformerFactoryWithOptions(cn.clientset, 0, informers.WithTweakListOptions(func(o *metav1.ListOptions) {
		if !o.Watch {
			o.ResourceVersion = "0"
		}
	}))
	inspect.WarningEventInformer(f)
	cn.insp.UseInformers(f)
	if m.live != nil {
		m.live.Attach(f, func() bool { return m.isActive(cn) })
	}
	wctx, cancel := context.WithCancel(context.Background())
	cn.stop = cancel
	f.Start(wctx.Done())
}

// Reset closes the connection kept for a context, so the next use opens it
// again with the cluster's current settings (a changed bastion, for one).
func (m *Manager) Reset(name string) {
	m.mu.RLock()
	c := m.conns[name]
	m.mu.RUnlock()
	if c != nil {
		m.drop(c)
	}
}

// CacheContext names the cluster whose saved data the pages may show: the
// active one, the one being connected, or the kubeconfig's current context
// (so saved data is ready while the connection is still opening).
func (m *Manager) CacheContext() string {
	m.mu.RLock()
	active, connecting := "", m.connecting
	if m.active != nil {
		active = m.active.name
	}
	m.mu.RUnlock()
	if active != "" {
		return active
	}
	if connecting != "" {
		return connecting
	}
	if _, current, err := kube.Contexts(m.opts); err == nil {
		return current
	}
	return ""
}
