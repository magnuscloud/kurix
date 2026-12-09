package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/magnuscloud/kurix/internal/live"
)

// WithLive enables GET /api/v1/watch, a Server-Sent Events stream that tells
// the UI which resource kinds changed. It carries no cluster data, only
// "refresh pods now" style hints, and accepts no input.
func (s *Server) WithLive(h *live.Hub) *Server {
	s.live = h
	return s
}

const heartbeat = 20 * time.Second

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	if s.live == nil {
		writeError(w, http.StatusNotImplemented, fmt.Errorf("live updates are not available"))
		return
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Tell the browser how long to wait before reconnecting.
	fmt.Fprint(w, "retry: 3000\n: connected\n\n")
	if err := rc.Flush(); err != nil {
		return
	}

	changes, cancel := s.live.Subscribe()
	defer cancel()
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case c := <-changes:
			b, _ := json.Marshal(c)
			if _, err := fmt.Fprintf(w, "event: change\ndata: %s\n\n", b); err != nil {
				return
			}
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}
