package rca_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/rca"
)

func demoEngine() rca.Engine {
	return rca.Engine{Inspector: inspect.New(demo.Clientset(), demo.ContextName, "demo").WithLogs(demo.Logs)}
}

func diagnose(t *testing.T, target string) *rca.Report {
	t.Helper()
	tg, err := rca.ParseTarget(target, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := demoEngine().Diagnose(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func hasSource(c rca.Cause, src string) bool {
	for _, cit := range c.Citations {
		if cit.Source == src {
			return true
		}
	}
	return false
}

func TestDemoScenarios(t *testing.T) {
	cases := []struct {
		target, id string
		conf       rca.Confidence
		sources    []string // evidence the top cause must cite
		inTitle    string
		fixHas     string
	}{
		{"application-dev/payment-service", "dependency.endpoint-changed", rca.High, []string{"previous-log", "rollout", "related"}, "DB_HOST", "--to-revision=3"},
		{"application-dev/notification-worker", "memory.limit-lowered", rca.High, []string{"status", "rollout"}, "512Mi to 256Mi", "--limits=memory=512Mi"},
		{"platform/report-generator", "image.changed", rca.High, []string{"status", "event", "rollout"}, "latset", "report-generator:1.4.2"},
		{"application-dev/checkout-service", "config.missing-reference", rca.High, []string{"status", "event", "related", "rollout"}, "password", "--to-revision=1"},
		{"analytics/spark-driver", "scheduling.insufficient-memory", rca.High, []string{"status", "event"}, "memory", "--requests=memory"},
		{"application-dev/pod/payment-service-7d9f8c2-akxps", "dependency.endpoint-changed", rca.High, []string{"previous-log"}, "DB_HOST", "deployment/payment-service"},
	}
	for _, tc := range cases {
		t.Run(tc.target, func(t *testing.T) {
			r := diagnose(t, tc.target)
			if r.Verdict != rca.VerdictFound || len(r.Causes) == 0 {
				t.Fatalf("verdict %s, summary %q", r.Verdict, r.Summary)
			}
			top := r.Causes[0]
			if top.ID != tc.id || top.Confidence != tc.conf {
				t.Fatalf("top cause = %s (%s), want %s (%s): %s", top.ID, top.Confidence, tc.id, tc.conf, top.Title)
			}
			if !strings.Contains(top.Title, tc.inTitle) {
				t.Errorf("title %q lacks %q", top.Title, tc.inTitle)
			}
			for _, s := range tc.sources {
				if !hasSource(top, s) {
					t.Errorf("cause does not cite %s evidence: %+v", s, top.Citations)
				}
			}
			var cmds []string
			for _, f := range top.Fixes {
				cmds = append(cmds, f.Command)
			}
			if !strings.Contains(strings.Join(cmds, "\n"), tc.fixHas) {
				t.Errorf("fixes %q lack %q", cmds, tc.fixHas)
			}
			if len(r.Checked) == 0 {
				t.Error("checked rules not listed")
			}
		})
	}
}

func TestUnknownWhenNoRuleMatches(t *testing.T) {
	r := diagnose(t, "analytics/job/ledger-reconcile-29071440")
	if r.Verdict != rca.VerdictUnknown || len(r.Causes) != 0 {
		t.Fatalf("verdict %s with causes %+v; want unknown", r.Verdict, r.Causes)
	}
	if !strings.Contains(r.Summary, "unknown") {
		t.Errorf("summary %q", r.Summary)
	}
	// The unexplained error line is still in the evidence.
	found := false
	for _, p := range r.Evidence.Pods {
		for _, l := range p.Logs {
			for _, e := range l.ErrorLines {
				found = found || strings.Contains(e.Text, "reconciliation mismatch")
			}
		}
	}
	if !found {
		t.Error("error line missing from evidence")
	}
}

func TestHealthyWorkload(t *testing.T) {
	r := diagnose(t, "application-dev/orders-api")
	if r.Verdict != rca.VerdictHealthy || r.Status != inspect.StatusHealthy || len(r.Causes) != 0 {
		t.Fatalf("got %s/%s with %d causes", r.Verdict, r.Status, len(r.Causes))
	}
}

func TestNotFound(t *testing.T) {
	_, err := demoEngine().Diagnose(context.Background(), rca.Target{Namespace: "application-dev", Name: "nope"})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v", err)
	}
}

// Secret values must never reach a report, whatever the workload.
func TestSecretValuesNeverInReport(t *testing.T) {
	e := demoEngine()
	h, err := e.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	reps := e.DiagnoseAll(context.Background(), h, 50)
	if len(reps) < 6 {
		t.Fatalf("diagnosed %d workloads", len(reps))
	}
	b, _ := json.Marshal(reps)
	if strings.Contains(string(b), "demo-placeholder") {
		t.Fatal("a Secret value leaked into the report")
	}
	if !strings.Contains(string(b), `"db-password"`) {
		t.Error("Secret key names should be listed")
	}
	// Explained problems come first, the unknown last.
	if reps[0].Verdict != rca.VerdictFound || reps[len(reps)-1].Verdict != rca.VerdictUnknown {
		t.Errorf("order: first %s, last %s", reps[0].Verdict, reps[len(reps)-1].Verdict)
	}
}

func TestParseTarget(t *testing.T) {
	cases := map[string]rca.Target{
		"ns/web":             {Namespace: "ns", Name: "web"},
		"ns/deploy/web":      {Namespace: "ns", Kind: "Deployment", Name: "web"},
		"sts/db":             {Namespace: "default", Kind: "StatefulSet", Name: "db"},
		"web":                {Namespace: "default", Name: "web"},
		"ns/cronjob/nightly": {Namespace: "ns", Kind: "CronJob", Name: "nightly"},
	}
	for in, want := range cases {
		got, err := rca.ParseTarget(in, "")
		if err != nil || got != want {
			t.Errorf("ParseTarget(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"a/b/c/d", "ns/widget/x", ""} {
		if _, err := rca.ParseTarget(bad, ""); err == nil {
			t.Errorf("ParseTarget(%q) accepted", bad)
		}
	}
}
