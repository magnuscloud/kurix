package inspect

import (
	"context"
	"io"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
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
