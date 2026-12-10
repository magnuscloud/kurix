package connect

import (
	"context"
	"time"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/fleet"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// Assess runs the networking, security and configuration assessment on
// the current cluster (read-only).
func (m *Manager) Assess(ctx context.Context, o assess.Options) (*assess.Report, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	return assess.Run(ctx, in, o)
}

// fleetStale is how old the active cluster's summary may get before a
// plain (non-scan) request refreshes it.
const fleetStale = time.Minute

// Fleet summarises every context. With scan, every cluster is read in the
// background (warm ones through their open connection, others through a
// short-lived one, SSM tunnel included); the call returns at once with
// Scanning set, and later calls return the results.
func (m *Manager) Fleet(ctx context.Context, scan bool) (*fleet.Overview, error) {
	list, err := m.Contexts()
	if err != nil {
		return nil, err
	}
	clusters := make([]fleet.Cluster, len(list))
	m.fleetMu.Lock()
	if m.fleetCache == nil {
		m.fleetCache = map[string]fleet.Cluster{}
	}
	activeIdx := -1
	for i, c := range list {
		cl := m.fleetCache[c.Name]
		cl.Context, cl.Source, cl.Access, cl.Account, cl.Region = c.Name, c.Source, c.Access, c.Account, c.Region
		cl.Server, cl.Active, cl.Switchable = c.Server, c.Active, true
		clusters[i] = cl
		if c.Active {
			activeIdx = i
		}
	}
	started := false
	if scan && !m.fleetScanning {
		m.fleetScanning, started = true, true
	}
	scanning := m.fleetScanning
	m.fleetMu.Unlock()

	if started {
		go m.scanFleet(list)
	} else if !scanning && activeIdx >= 0 {
		// Keep the cluster in use current without a full scan.
		c := &clusters[activeIdx]
		if !c.Scanned || c.ScannedAt == nil || time.Since(*c.ScannedAt) > fleetStale {
			fleet.Scan(ctx, c, func(context.Context) (*inspect.Inspector, func(), error) {
				in, err := m.Current()
				return in, nil, err
			})
			m.store(*c)
		}
	}
	o := fleet.Summarise(clusters)
	o.Scanning = scanning
	return o, nil
}

func (m *Manager) store(c fleet.Cluster) {
	c.Active = false
	m.fleetMu.Lock()
	m.fleetCache[c.Context] = c
	m.fleetMu.Unlock()
}

func (m *Manager) scanFleet(list []ContextInfo) {
	defer func() {
		m.fleetMu.Lock()
		m.fleetScanning = false
		m.fleetMu.Unlock()
	}()
	for _, c := range m.scanContexts(context.Background(), list) {
		m.store(c)
	}
}

// ScanAll scans every context now and waits for the result (the CLI).
func (m *Manager) ScanAll(ctx context.Context) (*fleet.Overview, error) {
	list, err := m.Contexts()
	if err != nil {
		return nil, err
	}
	return fleet.Summarise(m.scanContexts(ctx, list)), nil
}

func (m *Manager) scanContexts(ctx context.Context, list []ContextInfo) []fleet.Cluster {
	clusters := make([]fleet.Cluster, len(list))
	opens := make([]fleet.Open, len(list))
	for i, c := range list {
		clusters[i] = fleet.Cluster{Context: c.Name, Source: c.Source, Access: c.Access, Account: c.Account, Region: c.Region, Server: c.Server, Switchable: true}
		name := c.Name
		opens[i] = func(ctx context.Context) (*inspect.Inspector, func(), error) { return m.openForScan(ctx, name) }
	}
	fleet.ScanAll(ctx, clusters, opens, 3, 90*time.Second)
	return clusters
}

// openForScan reads a cluster without switching to it: a warm connection
// is reused; otherwise a client (and SSM tunnel) is opened and closed
// after the scan.
func (m *Manager) openForScan(ctx context.Context, name string) (*inspect.Inspector, func(), error) {
	m.mu.RLock()
	warm := m.conns[name]
	m.mu.RUnlock()
	if warm != nil && (warm.tunnel == nil || tunnelAlive(warm.tunnel)) {
		return warm.insp, nil, nil
	}
	opts := m.opts
	opts.Context = name
	var tunnel *onboard.Tunnel
	if st, err := onboard.LoadState(m.paths); err == nil {
		if c := st.ClusterByContext(name); c != nil && c.Access == onboard.AccessSSM {
			t, err := onboard.StartTunnelAuto(ctx, m.paths, *c)
			if err != nil {
				return nil, nil, err
			}
			tunnel = t
		}
	}
	c, err := kube.New(opts)
	if err == nil {
		err = probe(ctx, c)
	}
	if err != nil {
		tunnel.Stop()
		return nil, nil, err
	}
	return inspect.New(c.Clientset, c.ContextName, c.Host), func() { tunnel.Stop() }, nil
}
