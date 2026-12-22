package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/secretdata"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/web"
)

var webOpts struct {
	listen  string
	configs []string
	logs    bool
	// secretIdentities: files with age identities for the data of Secrets.
	secretIdentities []string
	kube             kubeFlags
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
  konmon web --logs --context prod # also show the logs of Pods
  konmon web --secrets-age-identity konmon-secrets.key  # show the data of Secrets

With --secrets-age-identity (only with a loopback --listen), the page of
a Secret shows its data as konmon run stored it, encrypted
(--secrets-age-recipient): the keys of each stored version and how they
changed; a value is shown on a click. A file encrypted with a passphrase
(age -p) asks for it. Give the flag once per file, e.g. the old and the
new key after a change of the recipient.`,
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
	webCmd.Flags().StringArrayVar(&webOpts.secretIdentities, "secrets-age-identity", nil, "File with age identities (private keys, plain or encrypted with a passphrase) to show the data of Secrets stored by konmon run --secrets-age-recipient. Can be given multiple times. Only with a loopback --listen.")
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
	if len(webOpts.secretIdentities) > 0 {
		if srv.AllowAnyHost {
			_ = ln.Close()
			return errors.New("--secrets-age-identity needs a loopback --listen: it would serve the data of Secrets to the network")
		}
		if srv.SecretIdentities, err = loadSecretIdentities(ctx, cmd, webOpts.secretIdentities); err != nil {
			_ = ln.Close()
			return err
		}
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

// loadSecretIdentities reads the identity files; a passphrase is read from
// the terminal (Ctrl-C ends it: ctx).
func loadSecretIdentities(ctx context.Context, cmd *cobra.Command, files []string) ([]age.Identity, error) {
	var ids []age.Identity
	for _, file := range files {
		passphrase := func() (string, error) {
			fd := int(os.Stdin.Fd())
			if !term.IsTerminal(fd) {
				return "", fmt.Errorf("%s is encrypted with a passphrase, but the input is not a terminal", file)
			}
			state, err := term.GetState(fd)
			if err != nil {
				return "", err
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Passphrase for %s: ", file)
			type read struct {
				b   []byte
				err error
			}
			done := make(chan read, 1)
			go func() {
				b, err := term.ReadPassword(fd)
				done <- read{b, err}
			}()
			select {
			case r := <-done:
				_, _ = fmt.Fprintln(cmd.ErrOrStderr())
				return string(r.b), r.err
			case <-ctx.Done():
				// ReadPassword still waits; echo on again.
				_ = term.Restore(fd, state)
				_, _ = fmt.Fprintln(cmd.ErrOrStderr())
				return "", ctx.Err()
			}
		}
		got, err := secretdata.LoadIdentities(file, passphrase)
		if err != nil {
			return nil, err
		}
		ids = append(ids, got...)
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "konmon web: data of Secrets shown, %d age identities loaded\n", len(ids))
	return ids, nil
}
