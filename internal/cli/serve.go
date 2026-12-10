package cli

import (
	"context"
	"errors"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/klog/v2"

	"github.com/magnuscloud/kurix/internal/api"
	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/demo"
	"github.com/magnuscloud/kurix/internal/explain"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/internal/live"
	"github.com/magnuscloud/kurix/internal/onboard"
	"github.com/magnuscloud/kurix/internal/rca"
	"github.com/magnuscloud/kurix/internal/setupapi"
	"github.com/magnuscloud/kurix/web"
)

// isLoopback reports whether a listen address only accepts local
// connections (127.0.0.1:8080, localhost:9100, [::1]:80).
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newServeCommand(g *globalOptions) *cobra.Command {
	var addr string
	var verbose bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the read-only API server and web UI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Quiet by default: only real problems reach the terminal. The UI
			// already shows cluster errors, so request and engine logs are
			// for --verbose only.
			level := slog.LevelWarn
			if verbose {
				level = slog.LevelInfo
			} else {
				// client-go logs through klog, and klog still prints errors to
				// stderr after SetOutput. Route everything to a logger that drops it.
				klog.SetLogger(logr.Discard())
			}
			log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			if verbose {
				klog.SetLogger(throttledKlog(log))
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			// Start even without a cluster, so the UI can explain how to
			// connect one instead of the process exiting.
			var engine api.Inspector
			var opts []api.Option
			// Watch the cluster so the UI updates as soon as something changes.
			hub := live.New(log)
			if g.demo {
				c := demoClient()
				in := demo.Wire(inspect.New(c.Clientset, c.ContextName, c.Host), c.Clientset)
				engine = localEngine{Engine: rca.Engine{Inspector: in}, fleet: demoFleet{main: in}}
				hub.Watch(ctx, c.Clientset)
				go demo.Simulate(ctx, c.Clientset)
			} else {
				paths, err := onboard.DefaultPaths()
				if err != nil {
					return err
				}
				// The manager follows context switches made in the UI,
				// including SSM tunnels to private EKS clusters.
				mgr := connect.New(g.kubeOptions(), paths, log).WithLive(hub)
				mgr.Informers = true
				defer mgr.Close()
				// Connect in the background so the UI is up at once (an SSM
				// tunnel can take several seconds); it shows "Connecting…".
				go func() {
					if err := mgr.Use(ctx, g.context); err != nil {
						log.Info("no cluster connected; the UI will show how to connect one", "err", err)
					}
				}()
				engine = mgr
				opts = append(opts, api.WithSnapshots(api.NewSnapshots(filepath.Join(paths.Home, "cache"))))
				// The setup API (AWS sign-in, discovery, writing kubeconfig)
				// is only for a browser on this machine.
				if isLoopback(addr) {
					svc, err := setupapi.New(paths, mgr, log)
					if err != nil {
						return err
					}
					svc.BaseCtx = ctx
					go svc.WarmOnStart()
					opts = append(opts, api.WithSetup(svc.Handler()))
				}
			}
			// "Explain this" stays off unless an AI endpoint is configured.
			if e := explain.FromEnv(); e.Enabled() {
				opts = append(opts, api.WithExplainer(e))
			}
			server := api.NewServer(engine, web.FS(), log, opts...).WithLive(hub)
			go server.SnapshotNamespaces(ctx)
			srv := &http.Server{
				Addr:              addr,
				Handler:           server.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
			}

			// Bind before anything slow, so the browser never sees
			// "connection refused".
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return err
			}
			errc := make(chan error, 1)
			go func() {
				log.Info("Kurix listening (read-only)", "addr", addr)
				errc <- srv.Serve(ln)
			}()

			select {
			case err := <-errc:
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			case <-ctx.Done():
				log.Info("shutting down")
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				return srv.Shutdown(shutdownCtx)
			}
		},
	}
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "log every API request and cluster error to the terminal")
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8080", "listen address (use 0.0.0.0:8080 inside a cluster)")
	return cmd
}

// throttledKlog sends client-go's own log lines (reflector retries and the
// like) to log, each distinct message at most once a minute, so one dead
// connection does not bury everything else.
func throttledKlog(log *slog.Logger) logr.Logger {
	var mu sync.Mutex
	last := map[string]time.Time{}
	return funcr.New(func(prefix, args string) {
		key := args
		if len(key) > 160 {
			key = key[:160]
		}
		mu.Lock()
		defer mu.Unlock()
		if t, ok := last[key]; ok && time.Since(t) < time.Minute {
			return
		}
		last[key] = time.Now()
		log.Info("client-go: " + strings.TrimSpace(prefix+" "+args))
	}, funcr.Options{})
}
