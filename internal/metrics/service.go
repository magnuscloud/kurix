package metrics

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"
)

// Service answers chart requests for one cluster connection. It finds the
// Prometheus once (and remembers the answer), runs only the queries a chart
// needs, and caches results briefly so that flipping between tabs or reloading
// a page costs nothing over a slow tunnel.
type Service struct {
	context string
	cfg     *Config
	hc      *http.Client
	base    *url.URL
	now     func() time.Time

	fixed       Querier // demo and tests: no discovery
	fixedTarget string

	mu       sync.Mutex
	q        Querier
	target   Target
	chosen   bool
	foundAt  time.Time
	failErr  error
	failedAt time.Time
	cache    map[string]cacheEntry
	flight   map[string]*call
}

type cacheEntry struct {
	at    time.Time
	chart *Chart
}

type call struct {
	done  chan struct{}
	chart *Chart
	err   error
}

// New returns a Service for a real cluster reached through hc and base.
func New(contextName string, hc *http.Client, base *url.URL, cfg *Config) *Service {
	return &Service{context: contextName, cfg: cfg, hc: hc, base: base, now: time.Now,
		cache: map[string]cacheEntry{}, flight: map[string]*call{}}
}

// NewFixed returns a Service over a given querier (the demo's, or a test's).
func NewFixed(q Querier, target string) *Service {
	return &Service{fixed: q, fixedTarget: target, now: time.Now, cache: map[string]cacheEntry{}, flight: map[string]*call{}}
}

const (
	foundTTL  = 10 * time.Minute // how long a discovered service is trusted
	failedTTL = time.Minute      // how long "no Prometheus" is remembered
)

func ttl(rng string) time.Duration {
	switch rng {
	case "1h":
		return 30 * time.Second
	case "6h":
		return time.Minute
	}
	return 2 * time.Minute
}

// resolve finds the querier, discovering the Prometheus when needed.
func (s *Service) resolve(ctx context.Context) (Querier, string, bool, error) {
	if s.fixed != nil {
		return s.fixed, s.fixedTarget, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if want := s.cfg.Get(s.context); want != "" {
		if t, err := ParseTarget(want); err == nil {
			if !s.chosen || s.target != t {
				s.q, s.target, s.chosen, s.failErr = &ProxyQuerier{HTTP: s.hc, Base: s.base, T: t}, t, true, nil
			}
			return s.q, t.String(), true, nil
		}
	}
	s.chosen = false
	if s.q != nil && s.now().Sub(s.foundAt) < foundTTL {
		return s.q, s.target.String(), false, nil
	}
	if s.failErr != nil && s.now().Sub(s.failedAt) < failedTTL {
		return nil, "", false, s.failErr
	}
	t, err := Discover(ctx, s.hc, s.base)
	if err != nil {
		if ctx.Err() == nil {
			s.failErr, s.failedAt = err, s.now()
		}
		return nil, "", false, err
	}
	s.q, s.target, s.foundAt, s.failErr = &ProxyQuerier{HTTP: s.hc, Base: s.base, T: t}, t, s.now(), nil
	return s.q, t.String(), false, nil
}

// Forget drops what was found, so the next request looks again (used after
// the person changes the service by hand).
func (s *Service) Forget() {
	s.mu.Lock()
	s.q, s.failErr, s.cache = nil, nil, map[string]cacheEntry{}
	s.mu.Unlock()
}

// Status reports whether charts are available, without running a chart.
func (s *Service) Status(ctx context.Context) Status {
	_, target, chosen, err := s.resolve(ctx)
	if err != nil {
		return Status{Reason: err.Error()}
	}
	return Status{Available: true, Target: target, Configured: chosen}
}

// Chart returns one chart. Concurrent identical requests share one run.
func (s *Service) Chart(ctx context.Context, r Request) (*Chart, error) {
	if err := validate(r); err != nil {
		return nil, err
	}
	_, target, _, err := s.resolve(ctx)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s", target, r.Scope, r.Kind, r.Namespace, r.Name, r.Metric, r.Range)
	s.mu.Lock()
	if e, ok := s.cache[key]; ok && !r.Fresh && s.now().Sub(e.at) < ttl(r.Range) {
		s.mu.Unlock()
		return e.chart, nil
	}
	if c, ok := s.flight[key]; ok {
		s.mu.Unlock()
		select {
		case <-c.done:
			return c.chart, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c := &call{done: make(chan struct{})}
	s.flight[key] = c
	s.mu.Unlock()

	// The run is not tied to this caller: a second caller may be waiting on it.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	c.chart, c.err = s.run(rctx, r)
	s.mu.Lock()
	delete(s.flight, key)
	if c.err == nil {
		s.cache[key] = cacheEntry{at: s.now(), chart: c.chart}
		if len(s.cache) > 400 {
			s.cache = map[string]cacheEntry{key: s.cache[key]}
		}
	}
	s.mu.Unlock()
	close(c.done)
	return c.chart, c.err
}

func (s *Service) run(ctx context.Context, r Request) (*Chart, error) {
	q, target, _, err := s.resolve(ctx)
	if err != nil {
		return nil, err
	}
	p := build(r)
	rs := ranges[r.Range]
	end := s.now().Truncate(rs.step)
	start := end.Add(-rs.d)

	type out struct {
		res []Result
		err error
	}
	outs := make([]out, len(p.queries))
	var wg sync.WaitGroup
	for i, qu := range p.queries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := q.QueryRange(ctx, qu.expr, start, end, rs.step)
			outs[i] = out{res, err}
		}()
	}
	wg.Wait()

	ch := &Chart{Metric: r.Metric, Title: p.title, Unit: p.unit, Range: r.Range, Step: int(rs.step.Seconds()), Source: "prometheus", Target: target, Series: []Series{}}
	var firstErr error
	for i, qu := range p.queries {
		o := outs[i]
		if o.err != nil {
			if qu.kind == "" && firstErr == nil {
				firstErr = o.err
			}
			continue
		}
		for _, res := range o.res {
			if len(res.Points) == 0 {
				continue
			}
			name := qu.name
			if qu.label != "" {
				if v := res.Labels[qu.label]; v != "" {
					name = v
				}
			}
			if name == "" {
				name = r.Name
			}
			if qu.kind != "" && allZero(res.Points) {
				continue
			}
			ch.Series = append(ch.Series, Series{Name: name, Kind: qu.kind, Points: res.Points})
		}
	}
	// Total first among data lines, references last; stable otherwise.
	sort.SliceStable(ch.Series, func(i, j int) bool { return ch.Series[i].Kind == "" && ch.Series[j].Kind != "" })
	if firstErr != nil && !hasData(ch) {
		if errors.Is(firstErr, context.DeadlineExceeded) {
			return nil, fmt.Errorf("prometheus took too long to answer (tried %s)", target)
		}
		return nil, firstErr
	}
	if !hasData(ch) {
		ch.Note = "Prometheus has no data for this in the selected period. The pod may be new, or the exporter that records this is not installed."
	} else if p.refs && !hasRef(ch) {
		ch.Note = "No request or limit lines: either none are set or kube-state-metrics is not scraped."
	}
	return ch, nil
}

func hasData(c *Chart) bool {
	for _, s := range c.Series {
		if s.Kind == "" {
			return true
		}
	}
	return false
}

func hasRef(c *Chart) bool {
	for _, s := range c.Series {
		if s.Kind == "request" || s.Kind == "limit" {
			return true
		}
	}
	return false
}

func allZero(p []Point) bool {
	for _, x := range p {
		if x[1] != 0 {
			return false
		}
	}
	return true
}

// Range runs one PromQL range query over the last d at the given step, for
// callers that analyse the series themselves (FinOps usage). The expression
// must come from Kurix, never from a request: names are validated by the
// caller. It returns ErrNoPrometheus's cause when none is found.
func (s *Service) Range(ctx context.Context, expr string, d, step time.Duration) ([]Result, error) {
	q, _, _, err := s.resolve(ctx)
	if err != nil {
		return nil, err
	}
	end := s.now().Truncate(step)
	return q.QueryRange(ctx, expr, end.Add(-d), end, step)
}
