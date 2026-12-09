// Package connect keeps track of which cluster Kurix is connected to. It
// switches kubeconfig contexts at runtime and opens the SSM tunnel that a
// private EKS cluster configured by `kurix aws configure` needs.
package connect

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/live"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// Manager holds the current connection. It implements the API's Inspector
// by delegating to the connected cluster, so a context switch needs no
// server restart.
type Manager struct {
	opts  kube.Options
	paths onboard.Paths
	log   *slog.Logger

	// switching serialises Use and tunnel restarts, which can take a while;
	// mu guards the fields and is only held briefly, so requests to the
	// current cluster keep flowing during a switch.
	switching sync.Mutex
	mu        sync.RWMutex
	insp      *inspect.Inspector
	context   string
	err       error
	tunnel    *onboard.Tunnel
	cluster   *onboard.Cluster // set when the context came from Kurix's AWS setup

	live      *live.Hub          // optional; fed from the connected cluster
	stopWatch context.CancelFunc // stops the current cluster's informers
}

// WithLive makes the manager feed hub from whichever cluster it is
// connected to, so live updates follow context switches.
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
	return &Manager{opts: opts, paths: paths, log: log, err: errors.New("not connected yet")}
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
}

// Contexts lists every context Kurix can switch to.
func (m *Manager) Contexts() ([]ContextInfo, error) {
	list, _, err := kube.Contexts(m.opts)
	if err != nil {
		return nil, err
	}
	st, _ := onboard.LoadState(m.paths)
	m.mu.RLock()
	active, connected := m.context, m.insp != nil
	m.mu.RUnlock()
	out := make([]ContextInfo, 0, len(list))
	for _, c := range list {
		ci := ContextInfo{Context: c, Source: "kubeconfig", Active: connected && c.Name == active}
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
// opening its SSM tunnel first if it has one. On failure the previous
// connection is kept.
func (m *Manager) Use(ctx context.Context, name string) error {
	opts := m.opts
	opts.Context = name
	if name == "" {
		_, current, err := kube.Contexts(opts)
		if err == nil {
			name = current
			opts.Context = current
		}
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

	m.switching.Lock()
	defer m.switching.Unlock()
	m.mu.RLock()
	old := m.tunnel
	m.mu.RUnlock()

	// One tunnel at a time: close the old one unless the same cluster
	// keeps using it.
	var tunnel *onboard.Tunnel
	if old != nil && cluster != nil && old.Context == cluster.Context && tunnelAlive(old) {
		tunnel = old
	}
	if old != nil && tunnel == nil && cluster != nil && cluster.Access == onboard.AccessSSM && old.Port == cluster.LocalPort {
		old.Stop() // it holds the port the new tunnel needs
	}
	if cluster != nil && cluster.Access == onboard.AccessSSM && tunnel == nil {
		m.log.Info("opening SSM tunnel", "context", name, "bastion", cluster.Bastion, "port", cluster.LocalPort)
		t, err := onboard.StartTunnel(ctx, m.paths, *cluster)
		if err != nil {
			m.noteFailure(err)
			return err
		}
		tunnel = t
	}

	c, err := kube.New(opts)
	if err == nil {
		err = probe(ctx, c)
	}
	if err != nil {
		if tunnel != nil && tunnel != old {
			tunnel.Stop()
		}
		m.noteFailure(err)
		return err
	}
	if old != nil && old != tunnel {
		old.Stop()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tunnel, m.cluster = tunnel, cluster
	m.insp = inspect.New(c.Clientset, c.ContextName, c.Host)
	m.context = c.ContextName
	m.err = nil
	if m.live != nil {
		if m.stopWatch != nil {
			m.stopWatch()
		}
		wctx, cancel := context.WithCancel(context.Background())
		m.stopWatch = cancel
		m.live.Watch(wctx, c.Clientset)
		m.live.Notify(live.AllKinds...)
	}
	return nil
}

func (m *Manager) noteFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.insp == nil {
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
	insp, err, t, c := m.insp, m.err, m.tunnel, m.cluster
	m.mu.RUnlock()
	if insp == nil {
		return nil, &inspect.ErrNotConnected{Reason: err}
	}
	if t != nil && c != nil && !tunnelAlive(t) {
		m.switching.Lock()
		defer m.switching.Unlock()
		m.mu.RLock()
		same := m.tunnel == t
		m.mu.RUnlock()
		if same {
			m.log.Warn("SSM tunnel closed; reopening", "context", c.Context, "output", t.Output())
			nt, terr := onboard.StartTunnel(context.Background(), m.paths, *c)
			if terr != nil {
				return nil, fmt.Errorf("the SSM tunnel to %s closed and could not be reopened: %w", c.Context, terr)
			}
			m.mu.Lock()
			m.tunnel = nt
			m.mu.Unlock()
		}
	}
	return insp, nil
}

// ContextName is the connected context, or "".
func (m *Manager) ContextName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.insp == nil {
		return ""
	}
	return m.context
}

// ConnectionError says why Kurix is not connected, or nil when it is.
func (m *Manager) ConnectionError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.insp != nil {
		return nil
	}
	return m.err
}

// Close closes the tunnel, if this process opened one.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopWatch != nil {
		m.stopWatch()
		m.stopWatch = nil
	}
	if m.tunnel != nil {
		m.tunnel.Stop()
		m.tunnel = nil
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
