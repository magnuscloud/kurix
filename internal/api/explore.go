package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/magnuscloud/kurix/internal/explore"
	"github.com/magnuscloud/kurix/internal/inspect"
)

// currentInspector is how the explorer and the log stream reach the cluster:
// the connection manager (and an Inspector itself) answer "which cluster is
// current".
type currentInspector interface {
	Current() (*inspect.Inspector, error)
}

// explorer returns the current cluster's explorer, or writes why there is
// none.
func (s *Server) explorer(w http.ResponseWriter, ctx context.Context) (*explore.Explorer, bool) {
	in, ok := s.currentInspector(w, ctx)
	if !ok {
		return nil, false
	}
	ex := in.Explorer()
	if ex == nil {
		writeError(w, http.StatusNotImplemented, errors.New("the resource explorer is not available"))
		return nil, false
	}
	return ex, true
}

func (s *Server) currentInspector(w http.ResponseWriter, ctx context.Context) (*inspect.Inspector, bool) {
	c, ok := s.insp.(currentInspector)
	if !ok {
		// Not connected: answer the way the other views do.
		if _, err := s.insp.Health(ctx); err != nil {
			respond(w, s.log, func() (any, error) { return nil, err })
			return nil, false
		}
		writeError(w, http.StatusNotImplemented, errors.New("this view is not available"))
		return nil, false
	}
	in, err := c.Current()
	if err != nil {
		respond(w, s.log, func() (any, error) { return nil, err })
		return nil, false
	}
	return in, true
}

// exploreError maps an explorer error to an HTTP answer.
func (s *Server) exploreError(w http.ResponseWriter, err error) {
	var ae *explore.APIError
	switch {
	case errors.Is(err, explore.ErrUnknownType):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, explore.ErrBadRequest):
		writeError(w, http.StatusBadRequest, err)
	case errors.As(err, &ae) && (ae.Code == 400 || ae.Code == 403 || ae.Code == 404 || ae.Code == 410):
		writeError(w, ae.Code, err)
	default:
		respond(w, s.log, func() (any, error) { return nil, err })
	}
}

// exploreTypes lists every resource type the cluster serves.
func (s *Server) exploreTypes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ex, ok := s.explorer(w, ctx)
	if !ok {
		return
	}
	ts, err := ex.Types(ctx)
	if err != nil {
		s.exploreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

// exploreList returns one page of objects of one type.
func (s *Server) exploreList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ex, ok := s.explorer(w, ctx)
	if !ok {
		return
	}
	q := r.URL.Query()
	o := explore.ListOptions{
		Namespace: q.Get("namespace"), LabelSelector: q.Get("labelSelector"), FieldSelector: q.Get("fieldSelector"),
		Continue: q.Get("continue"), Query: q.Get("q"),
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.ParseInt(l, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be a non-negative integer"))
			return
		}
		o.Limit = n
	}
	t, err := ex.List(ctx, q.Get("type"), o)
	if err != nil {
		s.exploreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// exploreDescribe is the describe view of one object.
func (s *Server) exploreDescribe(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ex, ok := s.explorer(w, ctx)
	if !ok {
		return
	}
	q := r.URL.Query()
	d, err := ex.Describe(ctx, q.Get("type"), q.Get("namespace"), q.Get("name"))
	if err != nil {
		s.exploreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// exploreYAML is one object as YAML, Secret values masked.
func (s *Server) exploreYAML(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ex, ok := s.explorer(w, ctx)
	if !ok {
		return
	}
	q := r.URL.Query()
	b, err := ex.YAML(ctx, q.Get("type"), q.Get("namespace"), q.Get("name"), q.Get("managed") == "1")
	if err != nil {
		s.exploreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"yaml": string(b)})
}

// maxLogStreams bounds how many log streams run at once, so a few open tabs
// cannot pile long-lived requests onto the API server (or its tunnel).
const maxLogStreams = 8

const maxTail = 20000

// logs streams a container's log as Server-Sent Events:
//
//	event: lines  data: {"lines":["...", ...]}
//	event: end    data: {"reason":"eof"}         (the log ended)
//	event: error  data: {"error":"..."}          (it could not be read)
//
// With follow=1 it stays open until the browser disconnects.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	o := inspect.LogStreamOptions{
		Namespace: q.Get("namespace"), Pod: q.Get("pod"), Container: q.Get("container"),
		Follow: q.Get("follow") == "1", Previous: q.Get("previous") == "1", Timestamps: q.Get("timestamps") == "1",
		TailLines: 500,
	}
	if o.Namespace == "" || o.Pod == "" {
		writeError(w, http.StatusBadRequest, errors.New("namespace and pod are required"))
		return
	}
	for _, p := range []struct {
		key string
		dst *int64
	}{{"tail", &o.TailLines}, {"since", &o.SinceSeconds}} {
		if v := q.Get(p.key); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("%s must be a non-negative integer", p.key))
				return
			}
			*p.dst = n
		}
	}
	if o.TailLines > maxTail {
		o.TailLines = maxTail
	}
	ctx0, cancel0 := s.ctx(r)
	in, ok := s.currentInspector(w, ctx0)
	cancel0()
	if !ok {
		return
	}
	select {
	case s.logSlots() <- struct{}{}:
		defer func() { <-s.logSlots() }()
	default:
		writeError(w, http.StatusTooManyRequests, errors.New("too many log streams are open; close one and try again"))
		return
	}

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	if rc.Flush() != nil {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	lines := make(chan string, 1024)
	done := make(chan error, 1)
	go func() {
		err := in.StreamLogs(ctx, o, func(l string) error {
			select {
			case lines <- l:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		done <- err
	}()

	send := func(event string, v any) bool {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// flush sends what has queued up as one event: a busy log is batched
	// instead of costing one event per line.
	flush := func(first string) bool {
		batch := []string{first}
		for len(batch) < 500 {
			select {
			case l := <-lines:
				batch = append(batch, l)
				continue
			default:
			}
			break
		}
		return send("lines", map[string]any{"lines": batch})
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case l := <-lines:
			if !flush(l) {
				return
			}
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case err := <-done:
			for { // deliver what the reader queued before it finished
				select {
				case l := <-lines:
					if !flush(l) {
						return
					}
					continue
				default:
				}
				break
			}
			if err != nil && ctx.Err() == nil {
				s.log.Info("log stream ended", "pod", o.Pod, "err", err)
				send("error", map[string]string{"error": err.Error()})
			} else {
				send("end", map[string]string{"reason": "eof"})
			}
			return
		}
	}
}
