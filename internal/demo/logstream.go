package demo

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/explore"
	"github.com/magnuscloud/kurix/internal/inspect"
)

// LogStream streams the demo cluster's container logs: the canned log, then,
// when following a running container, a steady trickle of new lines.
func LogStream(ctx context.Context, o inspect.LogStreamOptions, emit func(string) error) error {
	text, err := Logs(ctx, inspect.LogRequest{Namespace: o.Namespace, Pod: o.Pod, Container: o.Container, Previous: o.Previous})
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	if o.TailLines > 0 && int64(len(lines)) > o.TailLines {
		lines = lines[int64(len(lines))-o.TailLines:]
	}
	now := time.Now()
	stamp := func(t time.Time, l string) string {
		if o.Timestamps {
			return t.UTC().Format("2006-01-02T15:04:05.000000000Z") + " " + l
		}
		return l
	}
	for i, l := range lines {
		if err := emit(stamp(now.Add(-time.Duration(len(lines)-i)*time.Second), l)); err != nil {
			return err
		}
	}
	if !o.Follow || o.Previous || text == "" {
		return nil
	}
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return nil
		case t := <-tick.C:
			var l string
			switch {
			case n%11 == 10:
				l = fmt.Sprintf("%s WARN  slow response from upstream: %dms", t.UTC().Format("2006-01-02T15:04:05.000Z"), 800+n*7%400)
			default:
				l = fmt.Sprintf("%s INFO  GET /api/v1/items 200 %dms", t.UTC().Format("2006-01-02T15:04:05.000Z"), 4+n*13%40)
			}
			if err := emit(stamp(t, l)); err != nil {
				return err
			}
		}
	}
}

// Wire gives an inspector over the demo clientset cs the demo cluster's logs
// and resource explorer.
func Wire(in *inspect.Inspector, cs kubernetes.Interface) *inspect.Inspector {
	return in.WithMetrics(Metrics(cs)).WithLogs(Logs).WithLogStream(LogStream).WithExplorer(explore.New(Backend(cs))).WithCharts(Charts()).WithExtra("finops.usage", demoUsage{cs}).WithExtra("finops.nodepools", nodePools)
}
