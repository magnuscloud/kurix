package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/magnuscloud/kurix/internal/finops"
)

const finopsSettingsPath = "/api/v1/finops/settings"

func (s *Server) finopser(w http.ResponseWriter) (FinOpser, bool) {
	if f, ok := s.insp.(FinOpser); ok {
		return f, true
	}
	writeError(w, http.StatusNotImplemented, errors.New("FinOps is not available"))
	return nil, false
}

// finops returns the cost estimate and the ranked savings opportunities.
func (s *Server) finops(w http.ResponseWriter, r *http.Request) {
	f, ok := s.finopser(w)
	if !ok {
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	respond(w, s.log, func() (any, error) { return f.FinOps(ctx) })
}

func (s *Server) finopsSettings(w http.ResponseWriter, _ *http.Request) {
	f, ok := s.finopser(w)
	if !ok {
		return
	}
	c, set := f.FinOpsSettings()
	writeJSON(w, http.StatusOK, map[string]any{"context": c, "settings": set})
}

func (s *Server) finopsSave(w http.ResponseWriter, r *http.Request) {
	f, ok := s.finopser(w)
	if !ok {
		return
	}
	var in finops.Settings
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := f.SetFinOpsSettings(in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	c, set := f.FinOpsSettings()
	writeJSON(w, http.StatusOK, map[string]any{"context": c, "settings": set})
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
