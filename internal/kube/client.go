// Package kube builds Kubernetes API clients for Kurix.
//
// Kurix works with any conformant cluster (EKS, AKS, GKE, on-prem). It
// authenticates with whatever the kubeconfig or in-cluster service account
// provides, so access is always bounded by the caller's Kubernetes RBAC.
package kube

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/magnuscloud/kurix/internal/explore"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/metrics"
)

// Options selects which cluster to talk to.
type Options struct {
	// Kubeconfig is an explicit kubeconfig path. Empty means the default
	// loading rules ($KUBECONFIG, then ~/.kube/config).
	Kubeconfig string
	// Context overrides the kubeconfig's current-context.
	Context string
	// Extra kubeconfig files merged after the default ones (Kurix's own
	// ~/.kurix/kubeconfig, written by `kurix aws configure`). Ignored when
	// Kubeconfig is set.
	Extra []string
}

// Client bundles the typed clientset with metadata about the connection.
type Client struct {
	Clientset   kubernetes.Interface
	ContextName string
	Host        string
	// Config is the REST configuration the clientset was built from, for
	// clients of other kinds (discovery, dynamic) that share its credentials
	// and transport.
	Config *rest.Config
}

// New returns a client. It tries the kubeconfig first and falls back to the
// in-cluster service account when running inside a Pod.
func New(opts Options) (*Client, error) {
	cfg, ctxName, err := restConfig(opts)
	if err != nil {
		return nil, err
	}
	cfg.UserAgent = "kurix"
	// Conservative client-side rate limits: Kurix is read-heavy and must
	// never put pressure on the API server it is diagnosing.
	cfg.QPS = 20
	cfg.Burst = 40

	if isLoopback(cfg.Host) {
		// An SSM tunnel: many large responses multiplexed over one HTTP/2
		// connection through it break with "stream error ... INTERNAL_ERROR".
		// One response per connection (HTTP/1.1) is what the tunnel carries well.
		cfg.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	// The typed clients speak protobuf: a fraction of the size of JSON and
	// quicker to decode, which matters most for big pod lists over a tunnel.
	// cfg itself stays JSON for the explorer's dynamic and raw requests.
	pcfg := rest.CopyConfig(cfg)
	pcfg.AcceptContentTypes = "application/vnd.kubernetes.protobuf,application/json"
	pcfg.ContentType = "application/vnd.kubernetes.protobuf"
	cs, err := kubernetes.NewForConfig(pcfg)
	if err != nil {
		return nil, fmt.Errorf("creating clientset: %w", err)
	}
	return &Client{Clientset: cs, ContextName: ctxName, Host: cfg.Host, Config: cfg}, nil
}

func loader(opts Options) clientcmd.ClientConfig {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if opts.Kubeconfig != "" {
		rules.ExplicitPath = opts.Kubeconfig
	} else {
		rules.Precedence = append(rules.Precedence, opts.Extra...)
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: opts.Context}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
}

// Context is a kubeconfig context Kurix can switch to.
type Context struct {
	Name      string `json:"name"`
	Cluster   string `json:"cluster"`
	Server    string `json:"server"`
	Namespace string `json:"namespace,omitempty"`
	Current   bool   `json:"current"`
}

// Contexts lists the contexts in the merged kubeconfig, sorted by name,
// and the name of the current one.
func Contexts(opts Options) ([]Context, string, error) {
	raw, err := loader(opts).RawConfig()
	if err != nil {
		return nil, "", fmt.Errorf("loading kubeconfig: %w", err)
	}
	current := raw.CurrentContext
	if opts.Context != "" {
		current = opts.Context
	}
	out := make([]Context, 0, len(raw.Contexts))
	for name, c := range raw.Contexts {
		ctx := Context{Name: name, Cluster: c.Cluster, Namespace: c.Namespace, Current: name == current}
		if cl, ok := raw.Clusters[c.Cluster]; ok {
			ctx.Server = cl.Server
		}
		out = append(out, ctx)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, current, nil
}

func restConfig(opts Options) (*rest.Config, string, error) {
	loader := loader(opts)

	cfg, err := loader.ClientConfig()
	if err == nil {
		raw, _ := loader.RawConfig()
		name := raw.CurrentContext
		if opts.Context != "" {
			name = opts.Context
		}
		return cfg, name, nil
	}

	// Fall back to in-cluster config only when no kubeconfig was requested.
	if opts.Kubeconfig == "" && os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		inCluster, icErr := rest.InClusterConfig()
		if icErr == nil {
			return inCluster, "in-cluster", nil
		}
	}
	if clientcmd.IsEmptyConfig(err) {
		return nil, "", ErrNoKubeconfig
	}
	return nil, "", fmt.Errorf("loading kubeconfig: %w", err)
}

// ErrNoKubeconfig means no kubeconfig was found and Kurix is not running
// inside a cluster, so there is nothing to connect to.
var ErrNoKubeconfig = errors.New("no Kubernetes cluster configured: no kubeconfig found " +
	"(connect your EKS clusters with Connect AWS in the UI or `kurix aws login`, set KUBECONFIG, " +
	"pass --kubeconfig or --context, or use --demo for the sample cluster)")

// isLoopback reports whether the API server address is this machine, as it
// is for a cluster reached through a local SSM tunnel.
func isLoopback(host string) bool {
	u, err := url.Parse(host)
	if err != nil || u.Host == "" {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// Inspector returns the read-only inspector for this connection, with the
// resource explorer attached.
func (c *Client) Inspector() *inspect.Inspector {
	in := inspect.New(c.Clientset, c.ContextName, c.Host)
	if c.Config != nil {
		if be, err := explore.NewKubeBackend(c.Config); err == nil {
			in.WithExplorer(explore.New(be))
		}
		if hc, err := rest.HTTPClientFor(c.Config); err == nil {
			if base, _, err := rest.DefaultServerUrlFor(c.Config); err == nil {
				in.WithCharts(metrics.New(c.ContextName, hc, base, metrics.DefaultConfig()))
			}
		}
	}
	return in
}
