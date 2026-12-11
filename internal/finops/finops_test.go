package finops_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/inspect"
)

func demoInspector() *inspect.Inspector {
	cs := demo.Clientset()
	return demo.Wire(inspect.New(cs, demo.ContextName, "test"), cs)
}

func run(t *testing.T, o finops.Options) *finops.Report {
	t.Helper()
	if o.Prices == nil {
		o.Prices = demo.Prices()
	}
	r, err := finops.Run(context.Background(), demoInspector(), o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.02 }

func TestBuiltinPrices(t *testing.T) {
	pb := &finops.PriceBook{Offline: true}
	ctx := context.Background()
	if p := pb.Lookup(ctx, "aws", "us-east-1", "m5.xlarge", 4, 16); !near(p.List, 0.192) || p.Guessed {
		t.Fatalf("m5.xlarge = %+v", p)
	}
	if p := pb.Lookup(ctx, "aws", "eu-central-1", "m5.large", 2, 8); !near(p.List, 0.096*1.14) {
		t.Fatalf("regional factor not applied: %+v", p)
	}
	if p := pb.Lookup(ctx, "aws", "us-east-1", "t3.medium", 2, 4); !near(p.List, 0.0416) {
		t.Fatalf("t3.medium = %+v", p)
	}
	if p := pb.Lookup(ctx, "azure", "eastus", "Standard_D4as_v4", 4, 16); !near(p.List, 0.192) {
		t.Fatalf("D4as_v4 = %+v", p)
	}
	p := pb.Lookup(ctx, "aws", "us-east-1", "z9.weird", 2, 8)
	if !p.Guessed || p.List <= 0 {
		t.Fatalf("unknown type should be an estimate: %+v", p)
	}
	if arm, ok := finops.ArmEquivalent("m5.2xlarge"); !ok || arm != "m6g.2xlarge" {
		t.Fatalf("arm equivalent = %q %v", arm, ok)
	}
}

func TestDemoReportAddsUp(t *testing.T) {
	r := run(t, finops.Options{})
	s := r.Summary
	if !s.UsageKnown || r.Usage.Source != "prometheus" {
		t.Fatalf("usage = %+v", r.Usage)
	}
	if !near(s.Used+s.RequestedIdle+s.Unallocated, s.Compute) {
		t.Fatalf("compute split %.2f+%.2f+%.2f != %.2f", s.Used, s.RequestedIdle, s.Unallocated, s.Compute)
	}
	if !near(s.Compute+s.Storage+s.LoadBalancer+s.ControlPlane, s.Total) {
		t.Fatalf("total %.2f is not the sum of its parts", s.Total)
	}
	var ns float64
	for _, n := range r.Namespaces {
		ns += n.Compute
	}
	if ns > s.Compute+0.01 {
		t.Fatalf("namespaces charged %.2f, more than the %.2f of compute", ns, s.Compute)
	}
	if ns+s.Unallocated > s.Compute+0.01 {
		t.Fatalf("namespace compute %.2f + unallocated %.2f exceeds node cost %.2f", ns, s.Unallocated, s.Compute)
	}
	if s.SpotNodes != 1 {
		t.Fatalf("spot nodes = %d", s.SpotNodes)
	}
}

func TestDemoOpportunities(t *testing.T) {
	r := run(t, finops.Options{})
	got := map[string]int{}
	last := math.MaxFloat64
	for _, o := range r.Opportunities {
		got[o.Type]++
		if o.Score > last {
			t.Fatalf("not sorted by score at %s", o.ID)
		}
		last = o.Score
		if len(o.Evidence) == 0 || o.Action == "" || o.Priority == "" || o.MonthlySavings < 1 {
			t.Fatalf("incomplete opportunity %+v", o)
		}
	}
	for _, typ := range []string{finops.TypeRightsize, finops.TypeIdle, finops.TypeUnusedPVC, finops.TypeUnusedLB, finops.TypeConsolidate, finops.TypeSpot, finops.TypeGraviton} {
		if got[typ] == 0 {
			t.Errorf("no %s opportunity in the demo", typ)
		}
	}
	if r.Summary.SavingsConservative <= 0 || r.Summary.SavingsConservative > r.Summary.SavingsTotal {
		t.Fatalf("savings conservative %.2f total %.2f", r.Summary.SavingsConservative, r.Summary.SavingsTotal)
	}
	// A failing workload must never be called idle or oversized.
	for _, o := range r.Opportunities {
		if o.Resource.Name == "payment-service" || o.Resource.Name == "notification-worker" {
			t.Fatalf("failing workload recommended: %+v", o)
		}
	}
}

func TestDiscountAndOverride(t *testing.T) {
	base := run(t, finops.Options{})
	half := run(t, finops.Options{Settings: finops.Settings{DiscountPercent: 50}})
	var b, h float64
	for _, n := range base.Nodes {
		if !n.Spot {
			b += n.Monthly
		}
	}
	for _, n := range half.Nodes {
		if !n.Spot {
			h += n.Monthly
		}
	}
	if !near(h*2, b) {
		t.Fatalf("50%% discount: %.2f vs %.2f", h, b)
	}
	ov := run(t, finops.Options{Settings: finops.Settings{PriceOverrides: map[string]float64{"m5.xlarge": 1}}})
	for _, n := range ov.Nodes {
		if !n.Spot && !near(n.ListHourly, 1) {
			t.Fatalf("override ignored on %s: %.3f", n.Name, n.ListHourly)
		}
	}
}

type noUsage struct{}

func (noUsage) Usage(context.Context) (*finops.Usage, error) { return nil, errors.New("down") }

func TestWithoutUsage(t *testing.T) {
	r := run(t, finops.Options{Usage: noUsage{}})
	if r.Summary.UsageKnown || r.Usage.Available {
		t.Fatal("usage should be unknown")
	}
	for _, o := range r.Opportunities {
		if o.Type == finops.TypeRightsize || o.Type == finops.TypeIdle {
			t.Fatalf("%s needs usage", o.Type)
		}
	}
	if r.Summary.Used != r.Summary.Compute-r.Summary.Unallocated && !near(r.Summary.RequestedIdle, 0) {
		t.Fatalf("without usage nothing can be called idle: %+v", r.Summary)
	}
}

func TestSettingsConfig(t *testing.T) {
	c := finops.ConfigIn(t.TempDir())
	if err := c.Set("ctx", finops.Settings{DiscountPercent: 200, PriceOverrides: map[string]float64{"a": -1, "b": 0.5}}); err != nil {
		t.Fatal(err)
	}
	got := c.Get("ctx")
	if got.DiscountPercent != 90 || len(got.PriceOverrides) != 1 {
		t.Fatalf("settings not normalised: %+v", got)
	}
	_ = time.Now
}
