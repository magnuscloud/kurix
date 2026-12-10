package connect

import (
	"context"
	"errors"
	"fmt"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/onboard"
	"sync"
	"time"
)

// ClusterCheck is the last connection check of one cluster context.
type ClusterCheck struct {
	Context   string    `json:"context"`
	State     string    `json:"state"` // checking, ok, failed
	Message   string    `json:"message,omitempty"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	TookMS    int64     `json:"tookMs,omitempty"`
}

func (m *Manager) setCheck(c ClusterCheck) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	if m.checkMap == nil {
		m.checkMap = map[string]ClusterCheck{}
	}
	m.checkMap[c.Context] = c
}

// Checks returns the last check of every context that has one.
func (m *Manager) Checks() map[string]ClusterCheck {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	out := make(map[string]ClusterCheck, len(m.checkMap))
	for k, v := range m.checkMap {
		out[k] = v
	}
	return out
}

// CheckClusters connects to each context in the background, four at a time
// (the SSM tunnel, the AWS token and the API server answering), and keeps
// the connection open, so picking a cluster later is instant. It is
// read-only. Contexts that are already being connected are skipped.
func (m *Manager) CheckClusters(contexts []string) {
	var todo []string
	for _, c := range contexts {
		if cur, ok := m.Checks()[c]; ok && cur.State == "checking" {
			continue
		}
		m.setCheck(ClusterCheck{Context: c, State: "checking"})
		todo = append(todo, c)
	}
	if len(todo) == 0 {
		return
	}
	go func() {
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, name := range todo {
			wg.Add(1)
			sem <- struct{}{}
			go func(name string) {
				defer wg.Done()
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				start := time.Now()
				err := m.warmOne(ctx, name)
				res := ClusterCheck{Context: name, State: "ok", CheckedAt: time.Now().UTC(), TookMS: time.Since(start).Milliseconds()}
				if err != nil {
					res.State, res.Message = "failed", m.explainFor(name, err).Error()
				}
				m.setCheck(res)
			}(name)
		}
		wg.Wait()
	}()
}

// explainConnect adds a next step to the usual Kubernetes-side failures.
func explainConnect(err error) string {
	msg := err.Error()
	switch {
	case contains(msg, "Unauthorized", "You must be logged in"):
		return "The API server did not accept your role. Ask the cluster owner to add an EKS access entry for it. (" + msg + ")"
	case contains(msg, "Forbidden"):
		return "Your role signed in but may not read this cluster. Ask the cluster owner for read access. (" + msg + ")"
	case contains(msg, "expired", "Token has expired", "SSO session"):
		return "Your AWS sign-in has expired. Sign in again above."
	}
	return msg
}

func contains(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}

// warmOne makes sure the context has a live, pinned connection: an existing
// one is pinged, otherwise its tunnel and client are opened. The connection
// stays open (the keep-alive loop looks after it) until Close.
func (m *Manager) warmOne(ctx context.Context, name string) error {
	m.mu.RLock()
	existing := m.conns[name]
	m.mu.RUnlock()
	if existing != nil && (existing.tunnel == nil || tunnelAlive(existing.tunnel)) {
		m.mu.Lock()
		existing.pinned = true
		m.mu.Unlock()
		if c, err := kube.New(withContext(m.opts, name)); err == nil {
			// A fresh client proves the credentials still work; the open
			// connection is kept.
			if err := probe(ctx, c); err != nil {
				return err
			}
		}
		return nil
	}
	if existing != nil {
		m.drop(existing)
	}
	var cluster *onboard.Cluster
	var tunnel *onboard.Tunnel
	if st, err := onboard.LoadState(m.paths); err == nil {
		if c := st.ClusterByContext(name); c != nil {
			cc := *c
			cluster = &cc
			if c.Access == onboard.AccessSSM {
				t, err := onboard.StartTunnelAuto(ctx, m.paths, cc)
				if err != nil {
					return err
				}
				tunnel = t
				if t.Bastion != "" && t.Bastion != cc.Bastion {
					m.rememberBastion(cc.ID, t.Bastion)
					cluster.Bastion = t.Bastion
				}
			}
		}
	}
	c, err := kube.New(withContext(m.opts, name))
	if err == nil {
		err = probe(ctx, c)
	}
	if err != nil {
		tunnel.Stop()
		return err
	}
	cn := &conn{name: c.ContextName, insp: inspect.New(c.Clientset, c.ContextName, c.Host), tunnel: tunnel, cluster: cluster,
		clientset: c.Clientset, pinned: true, lastUsed: time.Now()}
	m.mu.Lock()
	if dup := m.conns[name]; dup != nil { // opened meanwhile by Use
		m.mu.Unlock()
		tunnel.Stop()
		m.mu.Lock()
		dup.pinned = true
		m.mu.Unlock()
		return nil
	}
	m.conns[cn.name] = cn
	if name != cn.name {
		m.conns[name] = cn
	}
	m.mu.Unlock()
	m.queueInformers()
	m.keepAliveOnce.Do(func() { go m.keepAlive() })
	return nil
}

func withContext(o kube.Options, name string) kube.Options {
	o.Context = name
	return o
}

// keepAlive looks after every open connection that runs through an SSM
// tunnel. Every few seconds it checks the tunnel still accepts connections;
// a dead one is closed together with its informers (which would otherwise
// retry against a refused port and flood the log) and reopened, backing off
// while AWS refuses. It also pings live connections every few minutes: SSM
// ends a tunnel that sits idle for 20 minutes.
func (m *Manager) keepAlive() {
	for range time.Tick(15 * time.Second) {
		m.mu.RLock()
		var all []*conn
		seen := map[*conn]bool{}
		for _, c := range m.conns {
			if (c.pinned || c == m.active) && !seen[c] {
				seen[c] = true
				all = append(all, c)
			}
		}
		m.mu.RUnlock()
		for _, c := range all {
			m.upkeep(c)
		}
	}
}

func (m *Manager) upkeep(c *conn) {
	m.mu.RLock()
	t, cluster := c.tunnel, c.cluster
	m.mu.RUnlock()
	if t == nil || cluster == nil {
		if c.clientset != nil && time.Since(c.lastPing) > 4*time.Minute {
			c.lastPing = time.Now()
			_, _ = c.clientset.Discovery().ServerVersion()
		}
		return
	}
	if tunnelAlive(t) && onboard.PortOpen(t.Port) {
		c.failures = 0
		if c.clientset != nil && time.Since(c.lastPing) > 4*time.Minute {
			c.lastPing = time.Now()
			_, _ = c.clientset.Discovery().ServerVersion()
		}
		return
	}
	// Dead: stop the informers first, so they stop retrying.
	m.mu.Lock()
	stop := c.stop
	c.stop = nil
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
	if time.Now().Before(c.nextTry) {
		return
	}
	m.log.Info("SSM tunnel is down; reopening", "context", c.name)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Stop()
	nt, err := onboard.StartTunnelAuto(ctx, m.paths, *cluster)
	if err != nil {
		c.failures++
		back := 15 * time.Second << min(c.failures, 5)
		if back > 5*time.Minute {
			back = 5 * time.Minute
		}
		c.nextTry = time.Now().Add(back)
		m.log.Warn("could not reopen the SSM tunnel", "context", c.name, "err", err, "retry_in", back.String())
		m.setCheck(ClusterCheck{Context: c.name, State: "failed", Message: err.Error(), CheckedAt: time.Now().UTC()})
		return
	}
	c.failures = 0
	m.mu.Lock()
	c.tunnel = nt
	m.mu.Unlock()
	m.setCheck(ClusterCheck{Context: c.name, State: "ok", CheckedAt: time.Now().UTC()})
	m.startInformers(c)
}

// explainFor adds to a failure what to try next. A cluster set to Direct
// that cannot be reached over the network is told to use the SSM tunnel.
func (m *Manager) explainFor(name string, err error) error {
	if err == nil {
		return nil
	}
	st, serr := onboard.LoadState(m.paths)
	if serr == nil {
		if c := st.ClusterByContext(name); c != nil && c.Access == onboard.AccessDirect &&
			contains(err.Error(), "no answer", "i/o timeout", "timeout", "no such host", "connection refused", "unreachable", "dial tcp", "deadline exceeded", "EOF") {
			return fmt.Errorf("%s cannot be reached directly from this machine. Its API endpoint may be private. Open Configure on this cluster and choose \"SSM tunnel\" with a bastion host, then Save. (%v)", c.Name, err)
		}
	}
	return errors.New(explainConnect(err))
}

// queueInformers starts the WATCH-fed caches of the saved clusters one at a
// time, after the cluster in use has loaded its own. Loading every cluster's
// pods, events and the rest at once over several SSM tunnels starves them
// all: list responses time out half-read and nothing finishes. Waiting a
// turn finishes each, and switching to a saved cluster is then instant.
func (m *Manager) queueInformers() {
	if !m.Informers || !m.informersBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer m.informersBusy.Store(false)
		for round := 0; round < 3; round++ {
			m.mu.RLock()
			var todo []*conn
			seen := map[*conn]bool{}
			for _, c := range m.conns {
				if c.pinned && c.stop == nil && !seen[c] {
					seen[c] = true
					todo = append(todo, c)
				}
			}
			active := m.active
			m.mu.RUnlock()
			if len(todo) == 0 {
				return
			}
			if active != nil {
				waitSynced(active, 2*time.Minute)
			}
			for _, c := range todo {
				m.startInformers(c)
				waitSynced(c, 2*time.Minute)
			}
		}
	}()
}

// waitSynced waits until the connection's caches have loaded, up to max.
func waitSynced(c *conn, max time.Duration) {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if c.insp.CacheSynced() || c.clientset == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
