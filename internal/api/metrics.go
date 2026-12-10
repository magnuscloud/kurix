package api

import (
	"errors"
	"net/http"

	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/metrics"
)

// charts returns the current cluster's chart service, or writes why not.
func (s *Server) charts(w http.ResponseWriter, r *http.Request) (*metrics.Service, bool) {
	in, ok := s.currentInspector(w, r.Context())
	if !ok {
		return nil, false
	}
	c := in.Charts()
	if c == nil {
		writeError(w, http.StatusNotImplemented, errors.New("history charts are not available"))
		return nil, false
	}
	return c, true
}

// metricsStatus says whether Prometheus charts are available.
func (s *Server) metricsStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	in, ok := s.currentInspector(w, ctx)
	if !ok {
		return
	}
	c := in.Charts()
	if c == nil {
		writeJSON(w, http.StatusOK, metrics.Status{Reason: "history charts are not available"})
		return
	}
	writeJSON(w, http.StatusOK, c.Status(ctx))
}

// metricsChart draws one chart from Prometheus (read-only queries).
func (s *Server) metricsChart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	c, ok := s.charts(w, r.WithContext(ctx))
	if !ok {
		return
	}
	q := r.URL.Query()
	ch, err := c.Chart(ctx, metrics.Request{
		Scope: q.Get("scope"), Kind: q.Get("kind"), Namespace: q.Get("namespace"), Name: q.Get("name"),
		Metric: q.Get("metric"), Range: q.Get("range"), Fresh: connect.Forced(ctx),
	})
	switch {
	case errors.Is(err, metrics.ErrBadRequest):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, metrics.ErrNoPrometheus):
		// Not a failure of Kurix: the UI explains what to do.
		writeJSON(w, http.StatusOK, map[string]any{"unavailable": err.Error()})
	case err != nil:
		respond(w, s.log, func() (any, error) { return nil, err })
	default:
		writeJSON(w, http.StatusOK, ch)
	}
}
