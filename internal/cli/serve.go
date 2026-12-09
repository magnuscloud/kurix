package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/klog/v2"

	"github.com/magnuscloud/kurix/internal/api"
	"github.com/magnuscloud/kurix/internal/inspect"
	"github.com/magnuscloud/kurix/web"
)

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
				klog.SetOutput(io.Discard)
				klog.LogToStderr(false)
			}
			log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			// Start even without a cluster, so the UI can explain how to
			// connect one instead of the process exiting.
			var engine api.Inspector
			if in, err := g.inspector(); err != nil {
				log.Info("no cluster connected; the UI will show how to connect one", "err", err)
				engine = inspect.Unavailable{Reason: err}
			} else {
				engine = in
			}
			srv := &http.Server{
				Addr:              addr,
				Handler:           api.NewServer(engine, web.FS(), log).Handler(),
				ReadHeaderTimeout: 10 * time.Second,
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			errc := make(chan error, 1)
			go func() {
				log.Info("Kurix listening (read-only)", "addr", addr)
				errc <- srv.ListenAndServe()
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
