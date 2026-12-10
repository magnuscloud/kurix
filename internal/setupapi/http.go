package setupapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/magnuscloud/kurix/internal/metrics"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// Prefix is where the setup API is mounted.
const Prefix = "/api/v1/setup/"

// Handler returns the setup API. Mount it at Prefix.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Prefix+"aws/status", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.status(r.Context(), r.URL.Query().Get("tools") != "0")
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"aws/login", func(w http.ResponseWriter, r *http.Request) {
		var in onboard.SSOConfig
		if !decode(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		j, err := s.StartLogin(ctx, in)
		reply(w, j, err)
	})
	mux.HandleFunc("POST "+Prefix+"aws/login/cancel", func(w http.ResponseWriter, _ *http.Request) {
		s.CancelLogin()
		reply(w, map[string]bool{"ok": true}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"aws/logout", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]bool{"ok": true}, s.Logout())
	})
	mux.HandleFunc("POST "+Prefix+"aws/sts", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Credentials string `json:"credentials"`
			Name        string `json:"name"`
		}
		if !decode(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		a, err := s.PasteSTS(ctx, in.Credentials, in.Name)
		reply(w, a, err)
	})
	mux.HandleFunc("POST "+Prefix+"aws/sts/forget", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AccountID string `json:"accountId"`
		}
		if !decode(w, r, &in) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.ForgetSTS(in.AccountID))
	})
	mux.HandleFunc("GET "+Prefix+"aws/accounts", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		st, err := s.Accounts(ctx, r.URL.Query().Get("refresh") == "1")
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, map[string]any{"accounts": st.Accounts, "regions": st.Regions}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"aws/accounts", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Accounts []Choice `json:"accounts"`
			Regions  []string `json:"regions"`
		}
		if !decode(w, r, &in) {
			return
		}
		st, err := s.SaveChoices(in.Accounts, in.Regions)
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, map[string]any{"accounts": st.Accounts, "regions": st.Regions}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"aws/discover", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		reply(w, map[string]bool{"started": true}, s.StartDiscovery(ctx))
	})
	mux.HandleFunc("POST "+Prefix+"aws/discover/cancel", func(w http.ResponseWriter, _ *http.Request) {
		s.CancelDiscovery()
		reply(w, map[string]bool{"ok": true}, nil)
	})
	mux.HandleFunc("GET "+Prefix+"aws/inventory", func(w http.ResponseWriter, _ *http.Request) {
		st, err := onboard.LoadState(s.Paths)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"aws/configure", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Clusters []onboard.Selection `json:"clusters"`
		}
		if !decode(w, r, &in) {
			return
		}
		out, err := s.Configure(in.Clusters)
		reply(w, map[string]any{"configured": out, "kubeconfig": s.Paths.Kubeconfig}, err)
	})
	mux.HandleFunc("GET "+Prefix+"aws/clusters", func(w http.ResponseWriter, _ *http.Request) {
		out, err := s.Clusters()
		reply(w, out, err)
	})
	mux.HandleFunc("POST "+Prefix+"aws/clusters/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []string `json:"ids"`
		}
		if !decode(w, r, &in) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.CheckClusters(in.IDs))
	})
	mux.HandleFunc("POST "+Prefix+"aws/clusters/add", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID        string `json:"id"`
			AccountID string `json:"accountId"`
			Region    string `json:"region"`
			Name      string `json:"name"`
		}
		if !decode(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		reply(w, map[string]bool{"ok": true}, s.AddCluster(ctx, in.ID, in.AccountID, in.Region, in.Name))
	})
	mux.HandleFunc("POST "+Prefix+"aws/clusters/save", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID      string `json:"id"`
			Access  string `json:"access"`
			Bastion string `json:"bastion"`
		}
		if !decode(w, r, &in) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.SaveCluster(in.ID, in.Access, in.Bastion))
	})
	mux.HandleFunc("POST "+Prefix+"aws/clusters/remove", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &in) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.RemoveCluster(in.ID))
	})
	// Which Prometheus service draws a cluster's charts (a small local file,
	// nothing in the cluster). An empty value goes back to discovery.
	mux.HandleFunc("GET "+Prefix+"metrics/config", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.promConfig()
		writeJSON(w, http.StatusOK, map[string]string{"context": r.URL.Query().Get("context"), "target": cfg.Get(r.URL.Query().Get("context"))})
	})
	mux.HandleFunc("POST "+Prefix+"metrics/config", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Context string `json:"context"`
			Target  string `json:"target"`
		}
		if !decode(w, r, &in) {
			return
		}
		in.Target = strings.TrimSpace(in.Target)
		if in.Context == "" {
			reply(w, nil, errors.New("context is required"))
			return
		}
		if in.Target != "" {
			if _, err := metrics.ParseTarget(in.Target); err != nil {
				reply(w, nil, err)
				return
			}
		}
		reply(w, map[string]bool{"ok": true}, s.promConfig().Set(in.Context, in.Target))
	})
	mux.HandleFunc("GET "+Prefix+"contexts", func(w http.ResponseWriter, _ *http.Request) {
		list, err := s.Conn.Contexts()
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, map[string]any{"contexts": list, "active": s.Conn.ContextName()}, nil)
	})
	mux.HandleFunc("POST "+Prefix+"connect", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Context string `json:"context"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Context == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "context is required"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		err := s.Conn.Use(ctx, in.Context)
		reply(w, map[string]string{"context": s.Conn.ContextName()}, err)
	})
	mux.HandleFunc(Prefix, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown setup endpoint"})
	})
	return LocalOnly(mux)
}

// LocalOnly refuses requests that did not come from this machine's own
// browser tab:
//   - the Host header must be a loopback name (stops DNS rebinding),
//   - a POST must carry X-Kurix-Request: 1 and a JSON body, which a
//     cross-site page cannot send without a CORS preflight Kurix never
//     approves, and any Origin must be the same host.
func LocalOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "setup is only available from this machine (open Kurix at http://127.0.0.1)"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-Kurix-Request") != "1" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Kurix-Request header or JSON body"})
				return
			}
			if o := r.Header.Get("Origin"); o != "" {
				u, err := url.Parse(o)
				if err != nil || u.Host != r.Host {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackHost(hostport string) bool {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request body: " + err.Error()})
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		status := http.StatusBadRequest
		code := ""
		switch {
		case errors.Is(err, onboard.ErrSessionExpired):
			status, code = http.StatusUnauthorized, "session_expired"
		case errors.Is(err, onboard.ErrNotSignedIn):
			status, code = http.StatusUnauthorized, "not_signed_in"
		}
		writeJSON(w, status, map[string]string{"error": err.Error(), "code": code})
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

func (s *Service) promConfig() *metrics.Config {
	return &metrics.Config{Path: filepath.Join(s.Paths.Home, "prometheus.json")}
}
