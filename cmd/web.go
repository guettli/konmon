package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/web"
)

var webOpts struct {
	listen  string
	configs []string
}

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Browse the findings and objects of the database in a web browser",
	Long: `Serve a web UI for the database of 'konmon run' on localhost: the open and
recently resolved findings, the stored objects of all types with their
revisions (as diffs), condition history and findings. Tables can be
sorted, filtered and searched. It only reads the database (also while
'konmon run' writes it) and never talks to the cluster.

It listens on 127.0.0.1 and answers only requests to localhost, so other
web sites cannot read it (DNS rebinding). Listening on another address
serves the UI to the network without authentication; do that only behind
a proxy which authenticates.

Examples:
  konmon web                       # http://127.0.0.1:8090
  konmon web --db /data/konmon.db --listen 127.0.0.1:9000
  konmon web --config ignore.yaml  # mark the findings ignore rules match`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return runWeb(ctx, cmd)
	},
}

func init() {
	webCmd.Flags().StringVar(&webOpts.listen, "listen", "127.0.0.1:8090", "Address to listen on. A non-loopback address serves the UI to the network without authentication.")
	webCmd.Flags().StringArrayVar(&webOpts.configs, "config", nil, "Config file with ignore rules: the findings they match are marked ignored and hidden by default. Can be given multiple times.")
	rootCmd.AddCommand(webCmd)
}

func runWeb(ctx context.Context, cmd *cobra.Command) error {
	cfg, err := config.Load(webOpts.configs)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", webOpts.listen)
	if err != nil {
		return err
	}
	// From the address bound, not the flag: a name may resolve to any IP.
	srv := &web.Server{
		Store: st, Config: cfg, DB: dbPath, Version: buildVersion(),
		AllowAnyHost: !web.IsLoopbackAddr(ln.Addr()),
		// Errors and slow requests.
		Log: slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil)),
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "konmon web: http://%s (database %s)\n", ln.Addr(), dbPath)
	if srv.AllowAnyHost {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning: not listening on loopback only: anyone who can reach the address can read the database.")
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := hs.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
