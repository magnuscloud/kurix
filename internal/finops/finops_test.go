package finops_test

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"sync"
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

type fakeAWS struct {
	od, spot float64
	err      error
	calls    int
	delay    time.Duration
	mu       sync.Mutex
}

func (f *fakeAWS) OnDemandHourly(context.Context, string, string) (float64, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.od, f.err
}
func (f *fakeAWS) SpotHourly(context.Context, string, string) (float64, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.spot, f.err
}

func TestLiveAWSPricesAndCache(t *testing.T) {
	src := &fakeAWS{od: 0.5, spot: 0.1}
	pb := &finops.PriceBook{Offline: true, CachePath: t.TempDir() + "/prices.json"}
	r := run(t, finops.Options{AWS: src, Prices: pb})
	for _, n := range r.Nodes {
		if n.Spot && !near(n.HourlyPrice, 0.1) {
			t.Fatalf("spot node should use the live Spot price: %+v", n)
		}
		if !n.Spot && !near(n.ListHourly, 0.5) {
			t.Fatalf("on-demand node should use the live price: %+v", n)
		}
	}
	first := src.calls
	if first == 0 || first > 3 {
		t.Fatalf("one request per instance type expected, got %d", first)
	}
	// Second run: answered from the day cache, no new AWS calls.
	run(t, finops.Options{AWS: src, Prices: pb})
	if src.calls != first {
		t.Fatalf("cache missed: %d calls then %d", first, src.calls)
	}
}

func TestLiveAWSFallsBack(t *testing.T) {
	src := &fakeAWS{err: errors.New("AccessDenied: no pricing:GetProducts")}
	r := run(t, finops.Options{AWS: src, Prices: &finops.PriceBook{Offline: true}})
	if src.calls != 1 {
		t.Fatalf("should stop asking after the first failure, calls = %d", src.calls)
	}
	var noted bool
	for _, n := range r.Notes {
		if strings.Contains(n, "Live AWS prices were not available") && strings.Contains(n, "pricing:GetProducts") {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("fallback not explained: %v", r.Notes)
	}
	for _, n := range r.Nodes {
		if !n.Spot && !near(n.ListHourly, 0.192) {
			t.Fatalf("built-in price expected: %+v", n)
		}
	}
}

func TestKarpenterPools(t *testing.T) {
	r := run(t, finops.Options{})
	var apps, spot *finops.Pool
	for i := range r.Pools {
		switch r.Pools[i].Name {
		case "apps":
			apps = &r.Pools[i]
		case "batch-spot":
			spot = &r.Pools[i]
		}
	}
	if apps == nil || spot == nil || apps.Provisioner != finops.ProvKarpenter {
		t.Fatalf("pools = %+v", r.Pools)
	}
	if spot.SpotNodes != 1 || apps.Karpenter == nil || apps.Karpenter.Blocked == "" || apps.Karpenter.Policy != "WhenEmpty" {
		t.Fatalf("NodePool not read: %+v %+v", spot, apps.Karpenter)
	}
	got := map[string]finops.Opportunity{}
	for _, o := range r.Opportunities {
		if o.Resource.Kind == "NodePool" && o.Resource.Name == "apps" {
			got[o.Type] = o
		}
	}
	c, ok := got[finops.TypeConsolidate]
	if !ok || !strings.Contains(c.Action, "WhenEmptyOrUnderutilized") || strings.Contains(c.Action, "desired size") {
		t.Fatalf("consolidation advice for Karpenter: %+v", c)
	}
	if s := got[finops.TypeSpot]; !strings.Contains(s.Action, "karpenter.sh/capacity-type") {
		t.Fatalf("spot advice for Karpenter: %+v", s)
	}
	// The Spot pool already uses Spot and Arm is not suggested for it.
	for _, o := range r.Opportunities {
		if o.Resource.Name == "batch-spot" {
			t.Fatalf("nothing to suggest for the Spot pool: %+v", o)
		}
	}
}

func TestLiveSpotUsedInSpotOpportunity(t *testing.T) {
	src := &fakeAWS{od: 0.2, spot: 0.1}
	r := run(t, finops.Options{AWS: src, Prices: &finops.PriceBook{Offline: true, CachePath: t.TempDir() + "/p.json"}})
	var spot *finops.Opportunity
	for i := range r.Opportunities {
		if r.Opportunities[i].Type == finops.TypeSpot {
			spot = &r.Opportunities[i]
		}
	}
	if spot == nil {
		t.Fatal("no spot opportunity")
	}
	// One eligible node at $0.2/h: saving (0.2-0.1)*730 = 73, not 65% of 146.
	if !near(spot.MonthlySavings, 73) || !strings.Contains(spot.Evidence[2], "live AWS Spot price history") {
		t.Fatalf("live spot not used: %.2f %v", spot.MonthlySavings, spot.Evidence)
	}
	for _, n := range r.Nodes {
		if n.Spot && strings.Contains(n.PriceSource, "(live") && strings.Contains(n.PriceSource, "(Spot)") {
			t.Fatalf("confusing label %q", n.PriceSource)
		}
	}
}

func TestBuiltinTableEmbedded(t *testing.T) {
	tb, err := finops.ParseTable(finops.BuiltinTableJSON())
	if err != nil {
		t.Fatal(err)
	}
	if tb.Updated == "" || finops.TableUpdated() != tb.Updated {
		t.Fatalf("table date missing: %q", tb.Updated)
	}
	pb := &finops.PriceBook{Offline: true}
	p := pb.Lookup(context.Background(), "aws", "us-east-1", "m5.large", 2, 8)
	if !near(p.List, 0.096) || !strings.Contains(p.Source, "built-in table of "+tb.Updated) {
		t.Fatalf("m5.large = %+v", p)
	}
	if p := pb.Lookup(context.Background(), "azure", "eastus", "Standard_D2as_v4", 2, 8); p.Guessed {
		t.Fatalf("azure entry missing: %+v", p)
	}
}

func TestLastKnownLivePriceBeatsBuiltin(t *testing.T) {
	path := t.TempDir() + "/prices.json"
	old := time.Now().Add(-10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	body := `{"aws|us-east-1|m5.large":{"List":0.5,"Spot":0.2,"At":"` + old + `"}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	pb := &finops.PriceBook{Offline: true, CachePath: path}
	p := pb.Lookup(context.Background(), "aws", "us-east-1", "m5.large", 2, 8)
	if p.List != 0.5 || !strings.Contains(p.Source, "last live price saved") {
		t.Fatalf("stale live price not used: %+v", p)
	}
	if p.Spot != 0 {
		t.Fatalf("a stale Spot price must not be used: %+v", p)
	}
	other := pb.Lookup(context.Background(), "aws", "us-east-1", "c5.large", 2, 4)
	if strings.Contains(other.Source, "last live") {
		t.Fatalf("unrelated type: %+v", other)
	}
}
