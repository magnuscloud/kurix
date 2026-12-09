// Package api exposes the Kurix engine over a read-only HTTP/JSON API
// and serves the bundled web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/live"
	"github.com/magnuscloud/kurix/internal/version"
)

// Inspector is the subset of the engine the API depends on. It is an
// interface so the server can be tested without a cluster.
type Inspector interface {
	Health(ctx context.Context) (*inspect.ClusterHealth, error)
	Nodes(ctx context.Context) ([]inspect.NodeInfo, error)
	Pods(ctx context.Context, namespace string) ([]inspect.PodInfo, error)
	Deployments(ctx context.Context, namespace string) ([]inspect.DeploymentInfo, error)
	Events(ctx context.Context, f inspect.EventFilter) ([]inspect.EventInfo, error)
}

// Server wires HTTP routes to the engine.
type Server struct {
	insp    Inspector
	ui      fs.FS // may be nil when the UI was not built
	log     *slog.Logger
	timeout time.Duration
	live    *live.Hub    // nil when live updates are off
	setup   http.Handler // local onboarding API; nil when not offered
}

// Option configures a Server.
type Option func(*Server)

// WithSetup mounts the local onboarding API (AWS SSO sign-in, EKS
// discovery, context switching) under /api/v1/setup/. It writes local
// files only, never to a cluster, and is offered only when Kurix listens on
// a loopback address.
func WithSetup(h http.Handler) Option { return func(s *Server) { s.setup = h } }

// NewServer returns a Server. ui may be nil.
func NewServer(insp Inspector, ui fs.FS, log *slog.Logger, opts ...Option) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{insp: insp, ui: ui, log: log, timeout: 30 * time.Second}
	for _, o := range opts {
		o(s)
	}
	return s
}

// SetupPrefix is where WithSetup's handler is mounted.
const SetupPrefix = "/api/v1/setup/"

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/v1/info", s.info)
	mux.HandleFunc("GET /api/v1/health", s.health)
	mux.HandleFunc("GET /api/v1/nodes", s.nodes)
	mux.HandleFunc("GET /api/v1/pods", s.pods)
	mux.HandleFunc("GET /api/v1/deployments", s.deployments)
	mux.HandleFunc("GET /api/v1/events", s.events)
	mux.HandleFunc("GET /api/v1/watch", s.watch)
	if s.setup != nil {
		mux.Handle(SetupPrefix, s.setup)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, errors.New("unknown API endpoint"))
	})
	mux.Handle("/", s.uiHandler())
	return s.logRequests(s.readOnly(securityHeaders(mux)))
}

// readOnly rejects every method that could change state. Nothing in the API
// writes to a cluster; future remediation endpoints will be added behind an
// explicit approval workflow rather than by relaxing this guard. The one
// exception is the local setup API, which writes Kurix's own files on this
// machine (kubeconfig, AWS config) and has its own loopback-only checks.
func (s *Server) readOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.setup != nil && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, SetupPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, errors.New("Kurix Phase 1 is read-only"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

// Unwrap lets http.ResponseController reach Flush on the real writer (SSE).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "duration", time.Since(start))
		}
	})
}

func (s *Server) ctx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), s.timeout)
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{
		"name":      "Kurix",
		"version":   version.Version,
		"commit":    version.Commit,
		"readOnly":  true,
		"connected": true,
		"live":      s.live != nil,
		"setup":     s.setup != nil,
	}
	if u, ok := s.insp.(inspect.Unavailable); ok {
		body["connected"] = false
		body["connectionError"] = u.Reason.Error()
	} else if c, ok := s.insp.(interface{ ConnectionError() error }); ok {
		if err := c.ConnectionError(); err != nil {
			body["connected"] = false
			body["connectionError"] = err.Error()
		}
	}
	if c, ok := s.insp.(interface{ ContextName() string }); ok {
		body["context"] = c.ContextName()
	}
	if c, ok := s.insp.(interface{ Connecting() string }); ok {
		if name := c.Connecting(); name != "" {
			body["connecting"] = name
		}
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	respond(w, s.log, func() (any, error) { return s.insp.Health(ctx) })
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	respond(w, s.log, func() (any, error) { return s.insp.Nodes(ctx) })
}

func (s *Server) pods(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ns := r.URL.Query().Get("namespace")
	respond(w, s.log, func() (any, error) { return s.insp.Pods(ctx, ns) })
}

func (s *Server) deployments(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ns := r.URL.Query().Get("namespace")
	respond(w, s.log, func() (any, error) { return s.insp.Deployments(ctx, ns) })
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	q := r.URL.Query()
	f := inspect.EventFilter{
		Namespace:   q.Get("namespace"),
		WarningOnly: strings.EqualFold(q.Get("type"), "warning"),
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, errors.New("limit must be a non-negative integer"))
			return
		}
		f.Limit = n
	}
	respond(w, s.log, func() (any, error) { return s.insp.Events(ctx, f) })
}

func respond(w http.ResponseWriter, log *slog.Logger, fn func() (any, error)) {
	v, err := fn()
	if err != nil {
		if inspect.IsNotConnected(err) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error(), "code": "no_cluster"})
			return
		}
		log.Info("engine error", "err", err)
		status := http.StatusBadGateway
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// uiHandler serves the single-page app, falling back to index.html for
// client-side routes.
func (s *Server) uiHandler() http.Handler {
	if s.ui == nil {
		return http.HandlerFunc(noUI)
	}
	if _, err := fs.Stat(s.ui, "index.html"); err != nil {
		return http.HandlerFunc(noUI)
	}
	files := http.FileServer(http.FS(s.ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(s.ui, p); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback.
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		files.ServeHTTP(w, r2)
	})
}

func noUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("Kurix API is running. The web UI was not bundled into this build; run `make build` to include it, or use the API under /api/v1/.\n"))
}
