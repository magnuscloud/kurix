package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/fleet"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/rca"
)

type assessEngine struct{ rca.Engine }

func (e assessEngine) Assess(ctx context.Context, o assess.Options) (*assess.Report, error) {
	return assess.Run(ctx, e.Inspector, o)
}

func (e assessEngine) Fleet(ctx context.Context, scan bool) (*fleet.Overview, error) {
	c := []fleet.Cluster{{Context: "kurix-demo", Active: true}}
	fleet.ScanAll(ctx, c, []fleet.Open{func(context.Context) (*inspect.Inspector, func(), error) { return e.Inspector, nil, nil }}, 1, 0)
	o := fleet.Summarise(c)
	o.Scanning = scan
	return o, nil
}

func assessServer() http.Handler {
	e := assessEngine{rca.Engine{Inspector: inspect.New(demo.Clientset(), demo.ContextName, "demo").WithLogs(demo.Logs)}}
	return NewServer(e, nil, nil).Handler()
}

func TestAssessEndpoint(t *testing.T) {
	h := assessServer()
	rec := do(t, h, http.MethodGet, "/api/v1/assess?area=network")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var r assess.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Areas) != 1 || r.Counts.High == 0 || r.Findings[0].Area != assess.Network {
		t.Fatalf("network assessment: %+v", r.Areas)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/assess?area=dns"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad area: %d", rec.Code)
	}
	var info map[string]any
	_ = json.Unmarshal(do(t, h, http.MethodGet, "/api/v1/info").Body.Bytes(), &info)
	if info["assess"] != true || info["clusters"] != true {
		t.Errorf("info = %v", info)
	}
	// Without an assessor the endpoint says so, and info hides the pages.
	plain := demoServer()
	if rec := do(t, plain, http.MethodGet, "/api/v1/assess"); rec.Code != http.StatusNotImplemented {
		t.Errorf("no assessor: %d", rec.Code)
	}
}

func TestAssessmentReports(t *testing.T) {
	h := assessServer()
	md := do(t, h, http.MethodGet, "/api/v1/report?format=md&scope=assessment&area=security")
	body := md.Body.String()
	if md.Code != http.StatusOK || !strings.Contains(md.Header().Get("Content-Disposition"), "kurix-assessment-security-kurix-demo-") ||
		!strings.Contains(body, "# Kurix security and rbac assessment") || !strings.Contains(body, "SEC-01") || strings.Contains(body, "NET-01") {
		t.Fatalf("assessment md: %d %v\n%.600s", md.Code, md.Header(), body)
	}
	full := do(t, h, http.MethodGet, "/api/v1/report?format=md").Body.String()
	if !strings.Contains(full, "## Root-cause analysis") || !strings.Contains(full, "## Assessment") || !strings.Contains(full, "NET-08") {
		t.Error("the health report should include the assessment")
	}
	if strings.Contains(full, "demo-placeholder") || strings.Contains(body, "demo-placeholder") {
		t.Fatal("a Secret value leaked into a report")
	}
}

func TestClustersEndpoint(t *testing.T) {
	rec := do(t, assessServer(), http.MethodGet, "/api/v1/clusters?scan=1")
	var o fleet.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v", rec.Code, err)
	}
	if !o.Scanning || len(o.Clusters) != 1 || o.Clusters[0].Status != inspect.StatusCritical || o.Clusters[0].Assessment.High == 0 {
		t.Fatalf("overview = %+v", o)
	}
	if rec := do(t, demoServer(), http.MethodGet, "/api/v1/clusters"); rec.Code != http.StatusNotImplemented {
		t.Errorf("no fleet: %d", rec.Code)
	}
}
