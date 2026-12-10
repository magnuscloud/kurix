package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/explain"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/rca"
)

func demoServer(opts ...Option) http.Handler {
	e := rca.Engine{Inspector: inspect.New(demo.Clientset(), demo.ContextName, "demo").WithLogs(demo.Logs)}
	return NewServer(e, nil, nil, opts...).Handler()
}

func TestRCAEndpoint(t *testing.T) {
	h := demoServer()
	rec := do(t, h, http.MethodGet, "/api/v1/rca?namespace=application-dev&kind=deploy&name=payment-service")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var r rca.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Verdict != rca.VerdictFound || r.Causes[0].ID != "dependency.endpoint-changed" {
		t.Fatalf("verdict %s, causes %+v", r.Verdict, r.Causes)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/rca?namespace=application-dev&name=missing"); rec.Code != http.StatusNotFound {
		t.Errorf("missing workload: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/rca?name=x"); rec.Code != http.StatusBadRequest {
		t.Errorf("no namespace: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/rca?namespace=a&name=b"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestReportEndpoint(t *testing.T) {
	h := demoServer()
	md := do(t, h, http.MethodGet, "/api/v1/report?format=md")
	if md.Code != http.StatusOK || !strings.HasPrefix(md.Header().Get("Content-Type"), "text/markdown") ||
		!strings.Contains(md.Header().Get("Content-Disposition"), `filename="kurix-report-kurix-demo-`) ||
		!strings.Contains(md.Body.String(), "## Root-cause analysis") {
		t.Fatalf("md: %d %v", md.Code, md.Header())
	}
	pdf := do(t, h, http.MethodGet, "/api/v1/report?format=pdf&namespace=platform&name=report-generator")
	if pdf.Code != http.StatusOK || pdf.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(pdf.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("pdf: %d %v", pdf.Code, pdf.Header())
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/report?format=docx"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad format: %d", rec.Code)
	}
}

func TestRCANotConnected(t *testing.T) {
	h := NewServer(inspect.Unavailable{Reason: errors.New("no kubeconfig")}, nil, nil).Handler()
	rec := do(t, h, http.MethodGet, "/api/v1/rca?namespace=a&name=b")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "no_cluster") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

type fakeProvider struct{ got string }

func (f *fakeProvider) Name() string { return "fake" }
func (f *fakeProvider) Explain(_ context.Context, instructions, evidence string) (string, error) {
	f.got = evidence
	return "It is the DB_HOST change.", nil
}

func TestExplainHiddenUnlessConfigured(t *testing.T) {
	h := demoServer()
	if rec := do(t, h, http.MethodGet, "/api/v1/explain?namespace=application-dev&name=payment-service"); rec.Code != http.StatusNotFound {
		t.Errorf("explain without provider: %d", rec.Code)
	}
	if !strings.Contains(do(t, h, http.MethodGet, "/api/v1/info").Body.String(), `"explain":false`) {
		t.Error("info should say explain is off")
	}
	p := &fakeProvider{}
	h = demoServer(WithExplainer(&explain.Explainer{P: p}))
	rec := do(t, h, http.MethodGet, "/api/v1/explain?namespace=application-dev&name=payment-service")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "DB_HOST change") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// The provider sees only the evidence bundle, which holds no Secret values.
	if !strings.Contains(p.got, "payments-db-v2") || strings.Contains(p.got, "demo-placeholder") {
		t.Errorf("bundle: %.200s", p.got)
	}
}
