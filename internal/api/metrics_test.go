package api

import (
	"testing"

	"github.com/magnuscloud/kurix/internal/metrics"
)

func TestMetricsChartDemo(t *testing.T) {
	ts := exploreDemo(t)
	var st metrics.Status
	if c := getJSON(t, ts.URL+"/api/v1/metrics/status", &st); c != 200 || !st.Available {
		t.Fatalf("status %d %+v", c, st)
	}
	var ch metrics.Chart
	u := ts.URL + "/api/v1/metrics/chart?scope=pod&namespace=application-dev&name=notification-worker-7d9f8c4-akxpu&metric=memory&range=6h"
	if c := getJSON(t, u, &ch); c != 200 {
		t.Fatalf("status %d", c)
	}
	var data, limit bool
	for _, s := range ch.Series {
		if s.Kind == "" && len(s.Points) > 100 {
			data = true
		}
		if s.Kind == "limit" {
			limit = true
		}
	}
	if !data || !limit || ch.Unit != "bytes" {
		t.Errorf("chart = %+v", ch)
	}
	for _, bad := range []string{
		"scope=pod&namespace=x&name=y&metric=memory&range=2h",
		"scope=pod&namespace=x&name=y%22%7D&metric=memory&range=1h",
		"scope=node&name=n&metric=restarts&range=1h",
	} {
		if c := getJSON(t, ts.URL+"/api/v1/metrics/chart?"+bad, nil); c != 400 {
			t.Errorf("%s: status %d, want 400", bad, c)
		}
	}
}
