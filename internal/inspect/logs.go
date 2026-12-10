package inspect

import (
	"bufio"
	"context"
	"github.com/magnuscloud/kurix/internal/metrics"
	"io"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/magnuscloud/kurix/internal/explore"
)

// LogRequest selects the container log to read.
type LogRequest struct {
	Namespace, Pod, Container string
	// Previous reads the log of the container's last terminated run.
	Previous bool
	// TailLines and LimitBytes bound how much is read.
	TailLines  int64
	LimitBytes int64
}

// LogFunc reads a container log. The demo cluster supplies its own,
// because a fake clientset cannot produce logs.
type LogFunc func(ctx context.Context, r LogRequest) (string, error)

// WithLogs makes the inspector read container logs through f instead of
// the API server. It returns the inspector for chaining.
func (in *Inspector) WithLogs(f LogFunc) *Inspector {
	in.logs = f
	return in
}

// Logs reads a container log (GET pods/log; read-only).
func (in *Inspector) Logs(ctx context.Context, r LogRequest) (string, error) {
	if in.logs != nil {
		return in.logs(ctx, r)
	}
	opts := &corev1.PodLogOptions{Container: r.Container, Previous: r.Previous}
	if r.TailLines > 0 {
		opts.TailLines = &r.TailLines
	}
	if r.LimitBytes > 0 {
		opts.LimitBytes = &r.LimitBytes
	}
	rc, err := in.cs.CoreV1().Pods(r.Namespace).GetLogs(r.Pod, opts).Stream(ctx)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	limit := r.LimitBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	b, err := io.ReadAll(io.LimitReader(rc, limit))
	return string(b), err
}

// Clientset is the read-only client the inspector uses. Callers in this
// module only issue GET and LIST requests through it.
func (in *Inspector) Clientset() kubernetes.Interface { return in.cs }

// Now is the inspector's clock.
func (in *Inspector) Now() time.Time { return in.now() }

// ContextName is the kubeconfig context the inspector reads.
func (in *Inspector) ContextName() string { return in.context }

// PodInfoOf converts a pod into Kurix's view of it, with its health,
// most telling reason and message.
func PodInfoOf(p *corev1.Pod) PodInfo { return podInfo(p) }

// NodeInfoOf converts a node into Kurix's view of it.
func NodeInfoOf(n *corev1.Node) NodeInfo { return nodeInfo(n) }

// DeploymentInfoOf converts a deployment into Kurix's view of it.
func DeploymentInfoOf(d *appsv1.Deployment) DeploymentInfo { return deploymentInfo(d) }

// EventInfoOf converts an event into Kurix's view of it.
func EventInfoOf(e *corev1.Event) EventInfo { return eventInfo(e) }

// Current returns the inspector itself. It lets an Inspector stand in for a
// connection manager wherever a "current cluster" is asked for.
func (in *Inspector) Current() (*Inspector, error) { return in, nil }

// WithExplorer gives the inspector a resource explorer (see package explore).
func (in *Inspector) WithExplorer(e *explore.Explorer) *Inspector {
	in.explore = e
	return in
}

// Explorer is the read-only resource explorer, or nil when there is none.
func (in *Inspector) Explorer() *explore.Explorer { return in.explore }

// LogStreamOptions selects what StreamLogs reads.
type LogStreamOptions struct {
	Namespace, Pod, Container string
	// Follow keeps the stream open and delivers new lines as they are written.
	Follow bool
	// Previous reads the container's last terminated run (never follows).
	Previous bool
	// Timestamps asks the kubelet to prefix every line with its time.
	Timestamps bool
	// TailLines starts at the last N lines; 0 reads from the start, up to
	// MaxLogBytes.
	TailLines int64
	// SinceSeconds only returns lines newer than that; 0 means all.
	SinceSeconds int64
}

// MaxLogBytes bounds a log read that has no tail.
const MaxLogBytes = 10 << 20

// maxLogLine is the longest log line delivered whole.
const maxLogLine = 1 << 20

// LogStreamFunc streams a container log, calling emit once per line. The demo
// cluster supplies its own.
type LogStreamFunc func(ctx context.Context, o LogStreamOptions, emit func(line string) error) error

// WithLogStream makes the inspector stream logs through f instead of the API
// server.
func (in *Inspector) WithLogStream(f LogStreamFunc) *Inspector {
	in.stream = f
	return in
}

// StreamLogs reads a container log line by line (GET pods/log; read-only). It
// returns when the log ends, ctx is cancelled, or emit fails. With Follow it
// stays open until then.
func (in *Inspector) StreamLogs(ctx context.Context, o LogStreamOptions, emit func(line string) error) error {
	if o.Previous {
		o.Follow = false
	}
	if in.stream != nil {
		return in.stream(ctx, o, emit)
	}
	opts := &corev1.PodLogOptions{Container: o.Container, Follow: o.Follow, Previous: o.Previous, Timestamps: o.Timestamps}
	if o.TailLines > 0 {
		opts.TailLines = &o.TailLines
	} else if !o.Follow {
		lim := int64(MaxLogBytes)
		opts.LimitBytes = &lim
	}
	if o.SinceSeconds > 0 {
		opts.SinceSeconds = &o.SinceSeconds
	}
	rc, err := in.cs.CoreV1().Pods(o.Namespace).GetLogs(o.Pod, opts).Stream(ctx)
	if err != nil {
		return err
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64*1024), maxLogLine)
	for sc.Scan() {
		if err := emit(sc.Text()); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// WithCharts gives the inspector a source of history charts (Prometheus).
func (in *Inspector) WithCharts(m *metrics.Service) *Inspector {
	in.charts = m
	return in
}

// Charts is the history chart service, or nil when there is none.
func (in *Inspector) Charts() *metrics.Service { return in.charts }
