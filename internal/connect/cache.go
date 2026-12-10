package connect

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/magnuscloud/kurix/internal/assess"
)

// The assessment lists about twenty kinds of object across the whole cluster
// (pods, services, RBAC, events, ...). Over an SSM tunnel that takes many
// seconds, and three pages ask for it, so it is kept: a recent result is
// returned at once and, when it is getting old, refreshed in the background.
const (
	assessRefreshAfter = 90 * time.Second // older results are refreshed behind the reply
	assessMaxAge       = 10 * time.Minute // older than this, wait for a fresh run
)

type assessEntry struct {
	rep        *assess.Report
	at         time.Time
	refreshing bool
}

type assessCache struct {
	mu       sync.Mutex
	entries  map[string]*assessEntry
	inflight map[string]chan struct{}
}

func assessKey(context string, o assess.Options) string {
	return fmt.Sprintf("%s|%s|%t", context, o.Area, o.IncludeSystem)
}

// Assess runs the networking, security and configuration assessment on the
// current cluster (read-only), through the cache.
func (m *Manager) Assess(ctx context.Context, o assess.Options) (*assess.Report, error) {
	in, err := m.Current()
	if err != nil {
		return nil, err
	}
	key := assessKey(in.ContextName(), o)
	run := func(ctx context.Context) (*assess.Report, error) { return assess.Run(ctx, in, o) }
	c := &m.assessC
	for {
		c.mu.Lock()
		if c.entries == nil {
			c.entries, c.inflight = map[string]*assessEntry{}, map[string]chan struct{}{}
		}
		if e := c.entries[key]; e != nil && time.Since(e.at) < assessMaxAge {
			if time.Since(e.at) > assessRefreshAfter && !e.refreshing {
				e.refreshing = true
				go func() {
					bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
					defer cancel()
					rep, err := run(bg)
					c.mu.Lock()
					defer c.mu.Unlock()
					if err == nil {
						c.entries[key] = &assessEntry{rep: rep, at: time.Now()}
					} else {
						e.refreshing = false
					}
				}()
			}
			rep := e.rep
			c.mu.Unlock()
			return rep, nil
		}
		if wait, busy := c.inflight[key]; busy {
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		c.inflight[key] = done
		c.mu.Unlock()

		// The run is not tied to this request, so a page that is left does
		// not throw the work away.
		type result struct {
			rep *assess.Report
			err error
		}
		ch := make(chan result, 1)
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			rep, err := run(bg)
			c.mu.Lock()
			if err == nil {
				c.entries[key] = &assessEntry{rep: rep, at: time.Now()}
			}
			delete(c.inflight, key)
			c.mu.Unlock()
			close(done)
			ch <- result{rep, err}
		}()
		select {
		case r := <-ch:
			return r.rep, r.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// prewarmAssess computes the assessment of the cluster that just became
// active, so the first visit to Networking or Security finds it ready.
func (m *Manager) prewarmAssess() {
	go func() {
		// Let the cluster's own caches load first: the two compete for the
		// same tunnel.
		if in, err := m.Current(); err == nil {
			for i := 0; i < 120 && !in.CacheSynced() && m.Informers; i++ {
				time.Sleep(500 * time.Millisecond)
			}
		}
		if in, err := m.Current(); err == nil {
			// The resource explorer's catalog of API types, so its page opens ready.
			if ex := in.Explorer(); ex != nil {
				bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				_, _ = ex.Types(bg)
				cancel()
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_, _ = m.Assess(ctx, assess.Options{})
	}()
}
