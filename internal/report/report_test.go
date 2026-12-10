package report_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/rca"
	"github.com/magnuscloud/kurix/internal/report"
)

func demoReports(t *testing.T) (*inspect.ClusterHealth, []*rca.Report) {
	t.Helper()
	e := rca.Engine{Inspector: inspect.New(demo.Clientset(), demo.ContextName, "demo").WithLogs(demo.Logs)}
	h, err := e.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h, e.DiagnoseAll(context.Background(), h, 15)
}

func TestHealthMarkdown(t *testing.T) {
	h, reps := demoReports(t)
	md := string(report.HealthDoc(h, reps, nil).Markdown())
	for _, want := range []string{
		"# Kurix health report: kurix-demo",
		"## Root-cause analysis",
		"Bad DB_HOST from the latest rollout",
		"kubectl rollout undo deployment/payment-service -n application-dev --to-revision=3",
		"Unknown: no rule matched",
		"| env DB_HOST | payment-service |",
		"values not read",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q", want)
		}
	}
	if strings.Contains(md, "demo-placeholder") {
		t.Fatal("a Secret value leaked into the report")
	}
}

func TestPDF(t *testing.T) {
	h, reps := demoReports(t)
	b, err := report.HealthDoc(h, reps, nil).PDF()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-")) || len(b) < 5000 {
		t.Fatalf("not a PDF (%d bytes)", len(b))
	}
	one, err := report.RCADoc(reps[0]).PDF()
	if err != nil || !bytes.HasPrefix(one, []byte("%PDF-")) {
		t.Fatalf("rca pdf: %v", err)
	}
}

func TestMarkdownEscapesTables(t *testing.T) {
	d := &report.Doc{Blocks: []report.Block{{Kind: "table", Header: []string{"a"}, Rows: [][]string{{"x | y\n<script>"}}}}}
	md := string(d.Markdown())
	if !strings.Contains(md, `x \| y &lt;script&gt;`) {
		t.Errorf("got %q", md)
	}
}
