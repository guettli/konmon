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
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/web"
)

var webOpts struct {
	listen  string
	configs []string
	logs    bool
	kube    kubeFlags
}

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Browse the findings and objects of the database in a web browser",
	Long: `Serve a web UI for the database of 'konmon run' on localhost: the open and
recently resolved findings, the stored objects of all types with their
revisions (as diffs), condition history and findings. Tables can be
sorted, filtered and searched. It only reads the database (also while
'konmon run' writes it) and does not talk to the cluster.

With --logs, the page of a Pod also shows the last lines of the logs of
its containers: konmon does not store logs, it reads them from the
cluster of the kubeconfig (--kubeconfig, --context), with your
permissions. The Pod there must be the stored one (same UID): a
database of another cluster shows no logs.

It listens on 127.0.0.1 and answers only requests to localhost, so other
web sites cannot read it (DNS rebinding). Listening on another address
serves the UI to the network without authentication; do that only behind
a proxy which authenticates.

Examples:
  konmon web                       # http://127.0.0.1:8090
  konmon web --db /data/konmon.db --listen 127.0.0.1:9000
  konmon web --config ignore.yaml  # mark the findings ignore rules match
  konmon web --logs --context prod # also show the logs of Pods`,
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
	webCmd.Flags().BoolVar(&webOpts.logs, "logs", false, "Show the logs of Pods, read from the cluster of the kubeconfig. Only with a loopback --listen.")
	webOpts.kube.register(webCmd.Flags())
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
	// Whoever runs konmon web can read the database file anyway; not to
	// the network: logs can contain secrets.
	srv.CrashLogs = !srv.AllowAnyHost
	if webOpts.logs {
		if srv.AllowAnyHost {
			_ = ln.Close()
			return errors.New("--logs needs a loopback --listen: it would serve logs read with your credentials to the network")
		}
		config, _, _, err := webOpts.kube.clients()
		if err != nil {
			_ = ln.Close()
			return err
		}
		if srv.Pods, err = corev1client.NewForConfig(config); err != nil {
			_ = ln.Close()
			return err
		}
		cluster, _ := webOpts.kube.describe()
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "konmon web: logs of Pods from %s\n", cluster)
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
