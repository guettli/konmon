package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog/v2"

	"github.com/guettli/konmon/internal/alertmanager"
	"github.com/guettli/konmon/internal/apihealth"
	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/crashlogs"
	"github.com/guettli/konmon/internal/credentials"
	"github.com/guettli/konmon/internal/monitor"
	"github.com/guettli/konmon/internal/podlogs"
	"github.com/guettli/konmon/internal/secretdata"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
	"github.com/guettli/konmon/internal/volumestats"
	"github.com/guettli/konmon/internal/watch"
	"github.com/guettli/konmon/internal/web"
)

var runOpts struct {
	kube                 kubeFlags
	clusterName          string
	namespaces           []string
	checks               checkFlags
	historyWindow        time.Duration
	revisions            bool
	noRevisionsFor       []string
	forDuration          time.Duration
	evalInterval         time.Duration
	discoveryInterval    time.Duration
	retention            time.Duration
	listen               string
	webListen            string
	webLogs              bool
	alertmanagerURLs     []string
	alertmanagerWatchdog bool
	resendResolved       time.Duration
	alertLogLines        int
	alertLogBytes        int
	storeCrashLogs       bool
	crashLogLines        int
	crashLogBytes        int
	crashLogRate         float64
	secretsRecipients    []string
	secretsRecipientFile string
	usageInterval        time.Duration
	volumeStatsInterval  time.Duration
	volumeStatsNodes     string
	credentialsInterval  time.Duration
}

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Watch the cluster, record history and send alerts",
	Long: `Watch all resource types of the cluster and store every change in the
SQLite database. Every --eval-interval all checks run on all objects. A
warning or critical finding which is open for at least --for fires and is
sent to Alertmanager (if --alertmanager-url is given); info findings (best
practice) are stored, but never sent.

The kubeconfig is found like kubectl does (KUBECONFIG, ~/.kube/config), or
in-cluster config is used when running in a Pod.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return run(cmd.Context())
	},
}

func init() {
	f := runCmd.Flags()
	runOpts.kube.register(f)
	f.StringVar(&runOpts.clusterName, "cluster-name", "", "Value of the 'cluster' label of alerts. Empty: no label.")
	f.StringSliceVarP(&runOpts.namespaces, "namespace", "n", nil,
		"Namespaces to look into. Objects of other namespaces are not stored and not checked, so a check cannot read them either; "+
			"cluster-scoped objects are always looked into. konmon still watches all namespaces: the permissions it needs do not change. "+
			"Comma-separated, glob patterns allowed. Default: all namespaces.")
	runOpts.checks.register(f)
	f.DurationVar(&runOpts.historyWindow, "history-window", 24*time.Hour, "How much condition history checks which use ctx.history can see.")
	f.BoolVar(&runOpts.revisions, "revisions", true, "Store a compressed copy of every changed object, not only the latest version.")
	f.StringSliceVar(&runOpts.noRevisionsFor, "no-revisions-for", nil, "Resource types (resource.group, globs allowed) to store without revisions.")
	f.DurationVar(&runOpts.forDuration, "for", 2*time.Minute, "How long a finding must be open before it fires.")
	f.DurationVar(&runOpts.evalInterval, "eval-interval", 30*time.Second, "Time between two evaluations of all objects.")
	f.DurationVar(&runOpts.discoveryInterval, "discovery-interval", 5*time.Minute, "Time between two discoveries of resource types (new CRDs).")
	f.DurationVar(&runOpts.retention, "retention", 30*24*time.Hour, "How long to keep history (revisions, condition changes, resolved findings, deleted objects, Node reboots). 0 keeps everything.")
	f.StringVar(&runOpts.listen, "listen", ":8080", "Address for /healthz (liveness), /readyz (readiness, startup) and /metrics. Empty disables it.")
	f.BoolVar(&runOpts.webLogs, "web-logs", false, "The web UI of --web-listen also shows the logs of Pods, read with the permissions of konmon (get on pods/log): "+
		"whoever can port-forward to konmon can read the logs of all Pods.")
	f.StringVar(&runOpts.webListen, "web-listen", "", "Serve the web UI (like konmon web) on this loopback address, e.g. 127.0.0.1:8090: in a Pod reachable with kubectl port-forward only. Empty disables it.")
	f.StringSliceVar(&runOpts.alertmanagerURLs, "alertmanager-url", nil, "Alertmanager base URL, e.g. http://alertmanager:9093. Can be given multiple times.")
	f.BoolVar(&runOpts.alertmanagerWatchdog, "alertmanager-watchdog", false, "Send an always-firing KonmonWatchdog alert, for a dead man's switch.")
	f.DurationVar(&runOpts.resendResolved, "resend-resolved", 15*time.Minute, "How long resolved alerts are re-sent to Alertmanager.")
	f.BoolVar(&runOpts.storeCrashLogs, "store-crash-logs", false, "Store the last log lines of container instances which failed (non-zero exit code, OOMKilled), "+
		"read once when konmon sees them end: they outlive the next restart and the Pod. The web UI shows them on the Pod page. "+
		"Logs can contain secrets: they are then in the database. Needs get on pods/log.")
	f.IntVar(&runOpts.crashLogLines, "crash-log-lines", crashlogs.DefaultLines, "Last log lines stored of a failed container instance (--store-crash-logs).")
	f.IntVar(&runOpts.crashLogBytes, "crash-log-bytes", crashlogs.DefaultMaxBytes, "Maximum size of the stored logs of a failed container instance; longer logs are cut at the front.")
	f.Float64Var(&runOpts.crashLogRate, "crash-log-rate", crashlogs.DefaultRate, "Reads of crash logs per second at most; a crash-looping container is read at most every 10 minutes.")
	f.StringArrayVar(&runOpts.secretsRecipients, "secrets-age-recipient", nil, "Store the data of Secrets, encrypted with age to this "+
		"post-quantum public key (age1pq1..., from age-keygen -pq; repeatable): once per change, read when the watch sees a new version. konmon run cannot decrypt it; "+
		"konmon web shows it with the identity. Not of Helm release and service account token Secrets. Needs get on secrets.")
	f.StringVar(&runOpts.secretsRecipientFile, "secrets-age-recipients-file", "", "Like --secrets-age-recipient: a file with one post-quantum public key (age1pq1...) per line.")
	f.IntVar(&runOpts.alertLogLines, "alert-log-lines", podlogs.DefaultLines, "Last log lines of the container in the 'logs' annotation of a firing alert about a Pod container "+
		"(of the previous instance if it restarted). Needs get on pods/log. 0 disables it.")
	f.DurationVar(&runOpts.usageInterval, "usage-interval", time.Minute, "Time between two samples of container CPU and memory use from the metrics API "+
		"(metrics-server), kept as hourly buckets for 'konmon suggest-requests', and the latest for checks which use container-usage "+
		"(container-memory-near-limit). 0 disables it; then disable those checks too.")
	f.DurationVar(&runOpts.volumeStatsInterval, "volume-stats-interval", time.Minute, "Time between two reads of the volume usage from the kubelets "+
		"(summary API via the API server, needs get on nodes/proxy), for checks which use volume-stats (pvc-almost-full). "+
		"0 disables it; then disable those checks too.")
	f.StringVar(&runOpts.volumeStatsNodes, "volume-stats-node-selector", defaultVolumeStatsNodeSelector,
		"Label selector of the Nodes whose kubelets are asked for volume usage. The default skips virtual kubelets.")
	f.DurationVar(&runOpts.credentialsInterval, "credentials-interval", 10*time.Minute, "Time between two reads of the data of Secrets "+
		"(needs list on secrets), for checks which use credentials (secret-credential-expires-soon, tls-host-mismatch). Only the expiry times, subjects and "+
		"issuers (and DNS names) of the certificates and tokens in them are kept. 0 disables it and those checks.")
	f.IntVar(&runOpts.alertLogBytes, "alert-log-bytes", podlogs.DefaultMaxBytes, "Maximum size of the 'logs' annotation; longer logs are cut at the front.")

	rootCmd.AddCommand(runCmd)
}

// runNamespaceExcluded reports whether the objects of a namespace are not
// looked into: outside of --namespace, or matched by --exclude-namespace.
// The monitor does the same for the objects of the watcher.
func runNamespaceExcluded(namespace string) bool {
	if len(runOpts.namespaces) > 0 && !matchGlob(namespace, runOpts.namespaces) {
		return true
	}
	return matchGlob(namespace, runOpts.checks.excludeNamespaces)
}

func globMatcher(patterns []string) (func(schema.GroupResource) bool, error) {
	patterns = slices.Clone(patterns)
	for i, p := range patterns {
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", p, err)
		}
		patterns[i] = strings.ToLower(p) // resource names are lowercase
	}
	return func(gr schema.GroupResource) bool {
		s := gr.String()
		for _, p := range patterns {
			if ok, _ := path.Match(p, s); ok {
				return true
			}
		}
		return false
	}, nil
}

// kubeFlags select the cluster, like kubectl.
type kubeFlags struct {
	kubeconfig string
	context    string
}

func (k *kubeFlags) register(f *pflag.FlagSet) {
	f.StringVar(&k.kubeconfig, "kubeconfig", "", "Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.")
	f.StringVar(&k.context, "context", "", "Kubeconfig context to use. Default: current context.")
}

func (k *kubeFlags) loader() (clientcmd.ClientConfig, *clientcmd.ClientConfigLoadingRules) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.ExplicitPath = k.kubeconfig
	overrides := &clientcmd.ConfigOverrides{CurrentContext: k.context}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides), loadingRules
}

// describe says which cluster the flags select, and where the kubeconfig
// comes from: "https://10.0.0.1:6443 (context \"prod\")" and
// "/home/me/.kube/config".
func (k *kubeFlags) describe() (cluster, kubeconfig string) {
	cc, loadingRules := k.loader()
	config, err := cc.ClientConfig()
	if err != nil {
		return "unknown", "unknown"
	}
	cluster = config.Host
	raw, err := cc.RawConfig()
	if err != nil || len(raw.Contexts) == 0 {
		return cluster, "in-cluster config"
	}
	name := k.context
	if name == "" {
		name = raw.CurrentContext
	}
	cluster += fmt.Sprintf(" (context %q)", name)
	if loadingRules.ExplicitPath != "" {
		return cluster, loadingRules.ExplicitPath
	}
	kubeconfig = strings.Join(loadingRules.GetLoadingPrecedence(), string(os.PathListSeparator))
	if os.Getenv(clientcmd.RecommendedConfigPathEnvVar) != "" {
		kubeconfig += " (from $" + clientcmd.RecommendedConfigPathEnvVar + ")"
	}
	return cluster, kubeconfig
}

// clients builds the Kubernetes clients.
func (k *kubeFlags) clients() (*rest.Config, dynamic.Interface, discovery.DiscoveryInterface, error) {
	cc, _ := k.loader()
	config, err := cc.ClientConfig()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("kubeconfig: %w", err)
	}
	config.QPS = 50
	config.Burst = 100
	config.UserAgent = "konmon/" + buildVersion()
	dyn, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, nil, nil, err
	}
	disc, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, nil, nil, err
	}
	return config, dyn, disc, nil
}

func run(ctx context.Context) error {
	log, err := newLogger()
	if err != nil {
		return err
	}
	// client-go logs reflector errors with klog; send them to our logger.
	klog.SetSlogLogger(log)

	engine, _, err := runOpts.checks.engine(log, nil)
	if err != nil {
		return err
	}
	ignore, err := runOpts.checks.ignorer()
	if err != nil {
		return err
	}
	ignore.warnExpired(log, time.Now())
	if runOpts.evalInterval <= 0 {
		return errors.New("--eval-interval must be positive")
	}
	if runOpts.discoveryInterval <= 0 {
		return errors.New("--discovery-interval must be positive")
	}
	if err := notNegative(
		flagValue{"--for", runOpts.forDuration},
		flagValue{"--history-window", runOpts.historyWindow},
		flagValue{"--retention", runOpts.retention},
		flagValue{"--resend-resolved", runOpts.resendResolved},
		flagValue{"--usage-interval", runOpts.usageInterval},
		flagValue{"--volume-stats-interval", runOpts.volumeStatsInterval},
		flagValue{"--credentials-interval", runOpts.credentialsInterval},
	); err != nil {
		return err
	}
	if runOpts.volumeStatsInterval == 0 {
		for _, d := range engine.Checks() {
			if slices.Contains(d.Uses, "volume-stats") {
				return fmt.Errorf("--volume-stats-interval=0, but check %s uses volume-stats: disable it with --disable-check %s", d.Name, d.Name)
			}
		}
	}
	if runOpts.credentialsInterval == 0 {
		// Not reading Secret data is a choice (no list on secrets wanted):
		// the checks which need it are off then, not an error.
		var off []string
		for _, d := range engine.Checks() {
			if slices.Contains(d.Uses, "credentials") {
				off = append(off, d.Name)
			}
		}
		if len(off) > 0 {
			log.Info("--credentials-interval=0: checks which read the data of Secrets are disabled", "checks", strings.Join(off, ","))
			runOpts.checks.disabled = append(runOpts.checks.disabled, off...)
			if engine, _, err = runOpts.checks.engine(log, nil); err != nil {
				return err
			}
		}
	}
	if runOpts.usageInterval == 0 {
		for _, d := range engine.Checks() {
			if slices.Contains(d.Uses, "container-usage") {
				return fmt.Errorf("--usage-interval=0, but check %s uses container-usage: disable it with --disable-check %s", d.Name, d.Name)
			}
		}
	}
	recipients, err := secretsRecipients(runOpts.secretsRecipients, runOpts.secretsRecipientFile)
	if err != nil {
		return err
	}
	if runOpts.crashLogLines <= 0 || runOpts.crashLogBytes <= 0 || runOpts.crashLogRate <= 0 {
		return errors.New("--crash-log-lines, --crash-log-bytes and --crash-log-rate must be positive")
	}
	if runOpts.alertLogLines < 0 {
		return errors.New("--alert-log-lines must not be negative")
	}
	if runOpts.alertLogBytes <= 0 {
		return errors.New("--alert-log-bytes must be positive")
	}
	noRevisions, err := globMatcher(runOpts.noRevisionsFor)
	if err != nil {
		return fmt.Errorf("--no-revisions-for: %w", err)
	}
	if _, err := globMatcher(runOpts.namespaces); err != nil {
		return fmt.Errorf("--namespace: %w", err)
	}

	config, dyn, disc, err := runOpts.kube.clients()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		// A rule may expire while konmon runs.
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				ignore.warnExpired(log, now)
			}
		}
	}()

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	var webLn net.Listener
	var webStore *store.Store
	if runOpts.webLogs && runOpts.webListen == "" {
		return errors.New("--web-logs needs --web-listen")
	}
	var webPods corev1client.PodsGetter
	if runOpts.webLogs {
		if webPods, err = corev1client.NewForConfig(config); err != nil {
			return err
		}
	}
	if runOpts.webListen != "" {
		// Before the watches start: a wrong address fails at once.
		if webLn, webStore, err = listenWeb(ctx, runOpts.webListen); err != nil {
			return err
		}
		defer func() { _ = webStore.Close() }()
		// Closed by Shutdown once served; this covers an error before.
		defer func() { _ = webLn.Close() }()
	}

	// The usage collector attributes Pods to workloads from the watch cache,
	// and crash logs are taken from the watch of Pods, so Pods are watched
	// while they run even if no check needs them.
	// The data of Secrets is read when the watch (metadata only) sees a
	// new version.
	pods, secretsGR := schema.GroupResource{Resource: "pods"}, schema.GroupResource{Resource: "secrets"}
	include := func(gr schema.GroupResource) bool {
		return engine.Watch(gr) || ((runOpts.usageInterval > 0 || runOpts.storeCrashLogs) && gr == pods) ||
			(len(recipients) > 0 && gr == secretsGR)
	}
	events := make(chan any, 10000)
	meta, err := metadata.NewForConfig(config)
	if err != nil {
		return err
	}
	watcher := &watch.Watcher{
		Dynamic:      dyn,
		Metadata:     meta,
		MetadataOnly: checks.MetadataOnly,
		Discovery:    disc,
		Include:      include,
		Events:       events,
		Log:          log,
	}

	var volumes *volumestats.Collector
	var volHistory *volumeHistory
	var core corev1client.CoreV1Interface
	if engine.UsesVolumeStats() {
		core, err = corev1client.NewForConfig(config)
		if err != nil {
			return err
		}
		volumes = &volumestats.Collector{Client: core.RESTClient(), MaxAge: 3*runOpts.volumeStatsInterval + time.Minute}
		pvcs := schema.GroupResource{Resource: "persistentvolumeclaims"}
		volHistory = &volumeHistory{st: st, uidOf: func(k checks.VolumeKey) string {
			if obj, _ := watcher.Get(pvcs, k.Namespace, k.PVC); obj != nil {
				return string(obj.GetUID())
			}
			return ""
		}}
	}

	var secrets *credentials.Collector
	if engine.UsesCredentials() {
		if core == nil {
			if core, err = corev1client.NewForConfig(config); err != nil {
				return err
			}
		}
		secrets = &credentials.Collector{
			Client: core, Namespaces: plainNamespaces(runOpts.namespaces),
			Skip:   skipNamespace(runOpts.namespaces, runOpts.checks.excludeNamespaces),
			MaxAge: 3*runOpts.credentialsInterval + time.Minute,
		}
	}

	var readyz *apihealth.Collector
	if engine.UsesAPIServerReadyz() {
		readyz = &apihealth.Collector{Client: disc.RESTClient(), MaxAge: 3*readyzInterval + time.Minute}
	}

	var containers *usage.Latest
	if engine.UsesContainerUsage() && runOpts.usageInterval > 0 {
		containers = &usage.Latest{MaxAge: 3*runOpts.usageInterval + time.Minute}
	}

	var notifier monitor.Notifier
	if len(runOpts.alertmanagerURLs) > 0 {
		labels := map[string]string{}
		if runOpts.clusterName != "" {
			labels["cluster"] = runOpts.clusterName
		}
		am := &alertmanager.Client{
			URLs:           runOpts.alertmanagerURLs,
			Labels:         labels,
			ResolveTimeout: 4 * runOpts.evalInterval,
			Watchdog:       runOpts.alertmanagerWatchdog,
			HTTP:           &http.Client{Timeout: 15 * time.Second},
			Docs:           alertDocs(engine),
		}
		if runOpts.alertLogLines > 0 {
			core, err := corev1client.NewForConfig(config)
			if err != nil {
				return err
			}
			am.Logs = &podlogs.Fetcher{
				Client: core,
				Cached: func(namespace, name string) (*unstructured.Unstructured, bool) {
					return watcher.Get(schema.GroupResource{Resource: "pods"}, namespace, name)
				},
				Lines:    runOpts.alertLogLines,
				MaxBytes: runOpts.alertLogBytes,
				Log:      log,
			}
		}
		notifier = am
	}
	var crashes *crashlogs.Collector
	var observePod func(*unstructured.Unstructured)
	if runOpts.storeCrashLogs {
		core, err := corev1client.NewForConfig(config)
		if err != nil {
			return err
		}
		crashes = &crashlogs.Collector{
			Client: core, Store: st, Lines: runOpts.crashLogLines, MaxBytes: runOpts.crashLogBytes, Rate: runOpts.crashLogRate,
			MaxAge: runOpts.retention, Log: log,
		}
		observePod = crashes.Observe
	}
	var secretData *secretdata.Collector
	var observeSecret func(*unstructured.Unstructured)
	var forgetSecret func(string)
	if len(recipients) > 0 {
		core, err := corev1client.NewForConfig(config)
		if err != nil {
			return err
		}
		secretData = &secretdata.Collector{Client: core, Store: st, Recipients: recipients, Log: log}
		observeSecret, forgetSecret = secretData.Observe, secretData.Delete
	}
	mon := monitor.New(monitor.Config{
		Checks:            engine,
		Ignore:            ignore.ignored,
		Escalate:          ignore.escalated,
		Namespaces:        runOpts.namespaces,
		ExcludeNamespaces: runOpts.checks.excludeNamespaces,
		StoreType:         storeTypeWith(engine, len(recipients) > 0),
		HistoryWindow:     runOpts.historyWindow,
		VolumeStats:       volumeStatsFunc(volumes, volHistory),
		NodeDisks:         nodeDisksFunc(volumes),
		ContainerUsage:    containerUsageFunc(containers),
		Credentials:       credentialsFunc(secrets),
		ServerVersions:    watcher.ServerVersions,
		APIServerReadyz:   readyzFunc(readyz),
		StoreRevisions: func(gr schema.GroupResource) bool {
			return runOpts.revisions && !noRevisions(gr)
		},
		For:            runOpts.forDuration,
		EvalInterval:   runOpts.evalInterval,
		ResendResolved: runOpts.resendResolved,
		Retention:      runOpts.retention,
		ObservePod:     observePod,
		ObserveSecret:  observeSecret,
		ForgetSecret:   forgetSecret,
		Log:            log,
	}, st, watcher, notifier)

	warnUnserved(engine, disc, log)
	names := make([]string, 0, len(engine.Checks()))
	for _, d := range engine.Checks() {
		names = append(names, d.Name)
	}
	log.Info("starting konmon", "version", buildVersion(), "server", config.Host, "db", dbPath,
		"alertmanagers", strings.Join(runOpts.alertmanagerURLs, ","), "checks", strings.Join(names, ","))

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return watcher.Run(ctx, runOpts.discoveryInterval) })
	g.Go(func() error { return mon.Run(ctx, events) })
	if crashes != nil {
		g.Go(func() error { return crashes.Run(ctx) })
	}
	if secretData != nil {
		g.Go(func() error { return secretData.Run(ctx) })
	}
	if runOpts.usageInterval > 0 {
		lookup := func(namespace, name string) *unstructured.Unstructured {
			if runNamespaceExcluded(namespace) {
				return nil
			}
			obj, synced := watcher.Get(pods, namespace, name)
			if !synced {
				return nil
			}
			return obj
		}
		g.Go(func() error { return collectUsage(ctx, st, dyn, lookup, containers, runOpts.usageInterval, log) })
	}
	if volumes != nil {
		g.Go(func() error {
			return collectVolumeStats(ctx, volumes, volHistory, core, runOpts.volumeStatsNodes, runOpts.volumeStatsInterval, log)
		})
	}
	if secrets != nil {
		g.Go(func() error { return collectCredentials(ctx, secrets, runOpts.credentialsInterval, log) })
	}
	if readyz != nil {
		g.Go(func() error { return collectReadyz(ctx, readyz, readyzInterval, log) })
	}
	if runOpts.listen != "" {
		var vf volumeFailures
		if volumes != nil {
			vf = volumes
		}
		var cf errSource
		if containers != nil {
			cf = containers
		}
		var sf errSource
		if secrets != nil {
			sf = secrets
		}
		var rf errSource
		if readyz != nil {
			rf = readyz
		}
		var extra []func(io.Writer)
		if secretData != nil {
			extra = append(extra, secretData.WriteMetrics)
		}
		srv := healthServer(runOpts.listen, mon, watcher, vf, cf, sf, rf, time.Now(), runOpts.evalInterval, extra...)
		g.Go(func() error {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("listen %s: %w", runOpts.listen, err)
			}
			return nil
		})
		g.Go(func() error {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return srv.Shutdown(shutdownCtx)
		})
	}
	if webLn != nil {
		srv := &web.Server{
			Store: webStore, Config: ignore.config, DB: dbPath, Version: buildVersion(), Log: log, MaxConcurrent: 2, Live: true,
		}
		srv.Pods = webPods
		srv.CrashLogs = runOpts.webLogs
		hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
		log.Info("web UI", "url", "http://"+webLn.Addr().String())
		g.Go(func() error {
			if err := hs.Serve(webLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("web UI on %s: %w", runOpts.webListen, err)
			}
			return nil
		})
		g.Go(func() error {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return hs.Shutdown(shutdownCtx)
		})
	}
	err = g.Wait()
	log.Info("stopped")
	return err
}

// listenWeb listens for the web UI of konmon run: only on a loopback
// address, since it has no authentication (in a Pod: kubectl
// port-forward). It opens a second, read-only handle of the database with
// few connections.
func listenWeb(ctx context.Context, addr string) (net.Listener, *store.Store, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("--web-listen: %w", err)
	}
	if !web.IsLoopbackAddr(ln.Addr()) {
		_ = ln.Close()
		return nil, nil, fmt.Errorf("--web-listen %s: only a loopback address (127.0.0.1, [::1]): the web UI has no authentication", addr)
	}
	// 2 for the requests the web UI limits (MaxConcurrent), 1 for a search.
	st, err := store.OpenLive(ctx, dbPath, 3)
	if err != nil {
		_ = ln.Close()
		return nil, nil, err
	}
	return ln, st, nil
}

// startupGrace is how long /healthz is OK before the first evaluation.
const startupGrace = 10 * time.Minute

// healthServer serves the probes:
//
//   - /readyz: OK while the last evaluation is recent; not OK before the
//     first one, so the Pod is Ready only once konmon really monitors. For
//     the readiness and the startup probe: the startup probe's
//     failureThreshold × periodSeconds is how long the first evaluation (the
//     initial sync) may take.
//   - /healthz: like /readyz, but OK for startupGrace before the first
//     evaluation. For the liveness probe; the grace keeps a Deployment
//     without a startup probe from killing a slow initial sync.
//   - /metrics: Prometheus metrics, to alert from outside when konmon does
//     not evaluate (konmon cannot report that about itself).
func healthServer(addr string, ev evaluations, types watchedTypes, volumes volumeFailures, containers, secrets, readyz errSource,
	started time.Time, evalInterval time.Duration, extra ...func(io.Writer),
) *http.Server {
	lastEvaluation := ev.LastEvaluation
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		writeMetrics(w, ev, types, volumes, containers, secrets, readyz, started, evalInterval, extra...)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		last := lastEvaluation()
		probeResponse(w, evaluatedRecently(last, time.Now(), evalInterval), last)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		last := lastEvaluation()
		now := time.Now()
		ok := evaluatedRecently(last, now, evalInterval) ||
			(last.IsZero() && now.Sub(started) < startupGrace)
		probeResponse(w, ok, last)
	})
	return &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}

// evaluations is what the health server needs of the monitor.
type evaluations interface {
	LastEvaluation() time.Time
	Evaluations() uint64
}

// watchedTypes is what the health server needs of the watcher.
type watchedTypes interface {
	Stale() []watch.StaleType
	Skipped() []watch.SkippedType
}

// volumeFailures is what the health server needs of the volume stats
// collector; nil if it does not run.
type volumeFailures interface {
	Failed() map[string]error
}

// errSource is what the health server needs of the latest container usage,
// of the credentials in Secrets and of /readyz; nil if no check uses them.
type errSource interface {
	Err() error
}

// writeMetrics writes the metrics in the Prometheus text format. A handful
// of gauges and one counter: no need for a client library.
func writeMetrics(w io.Writer, ev evaluations, types watchedTypes, volumes volumeFailures, containers, secrets, readyz errSource,
	started time.Time, evalInterval time.Duration, extra ...func(io.Writer),
) {
	defer func() {
		for _, e := range extra {
			e(w)
		}
	}()
	var lastSeconds float64
	if last := ev.LastEvaluation(); !last.IsZero() {
		lastSeconds = float64(last.UnixMilli()) / 1000
	}
	metrics := []struct {
		name, typ, help, labels string
		value                   float64
	}{
		{"konmon_build_info", "gauge", "Always 1; the version as label.", `{version="` + labelValue(buildVersion()) + `"}`, 1},
		{"konmon_start_time_seconds", "gauge", "Start time of the process, Unix seconds.", "", float64(started.Unix())},
		{"konmon_evaluation_interval_seconds", "gauge", "Time between two evaluations (--eval-interval).", "", evalInterval.Seconds()},
		{"konmon_evaluations_total", "counter", "Successful evaluations since the start.", "", float64(ev.Evaluations())},
		{"konmon_last_evaluation_timestamp_seconds", "gauge", "Time of the last successful evaluation, Unix seconds; 0 before the first.", "", lastSeconds},
	}
	for _, m := range metrics {
		_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s%s %s\n",
			m.name, m.help, m.name, m.typ, m.name, m.labels, strconv.FormatFloat(m.value, 'f', -1, 64))
	}
	// One series per type, so an alert can name it.
	_, _ = fmt.Fprint(w, "# HELP konmon_stale_resource_type_since_timestamp_seconds Watched resource types whose list and watch calls fail, "+
		"or whose first list has not finished: their objects are out of date. The value is the time of the first failed call "+
		"(or of the start of the informer), Unix seconds.\n"+
		"# TYPE konmon_stale_resource_type_since_timestamp_seconds gauge\n")
	var stale []watch.StaleType
	if types != nil {
		stale = types.Stale()
	}
	slices.SortFunc(stale, func(a, b watch.StaleType) int { return strings.Compare(a.String(), b.String()) })
	for _, t := range stale {
		_, _ = fmt.Fprintf(w, "konmon_stale_resource_type_since_timestamp_seconds{resource=\"%s\"} %d\n", labelValue(t.String()), t.Since.Unix())
	}
	_, _ = fmt.Fprint(w, "# HELP konmon_skipped_resource_type Resource types which are not watched because listing them failed "+
		"(reason: Forbidden, NotFound, MethodNotAllowed). Tried again at every discovery. Always 1.\n"+
		"# TYPE konmon_skipped_resource_type gauge\n")
	var skipped []watch.SkippedType
	if types != nil {
		skipped = types.Skipped()
	}
	slices.SortFunc(skipped, func(a, b watch.SkippedType) int { return strings.Compare(a.String(), b.String()) })
	for _, t := range skipped {
		_, _ = fmt.Fprintf(w, "konmon_skipped_resource_type{resource=\"%s\",reason=\"%s\"} 1\n", labelValue(t.String()), labelValue(t.Reason))
	}
	if containers != nil {
		failed := 0
		if containers.Err() != nil {
			failed = 1
		}
		_, _ = fmt.Fprintf(w, "# HELP konmon_container_usage_failed 1 if the metrics API (metrics-server) could not be read in the last try: "+
			"the memory use of containers is not checked. 0 if it worked or was not read yet.\n"+
			"# TYPE konmon_container_usage_failed gauge\n"+
			"konmon_container_usage_failed %d\n", failed)
	}
	if secrets != nil {
		failed := 0
		if secrets.Err() != nil {
			failed = 1
		}
		_, _ = fmt.Fprintf(w, "# HELP konmon_credentials_failed 1 if the Secrets could not be read in the last try: "+
			"expiring certificates and tokens in Secrets are not checked. 0 if it worked or was not read yet.\n"+
			"# TYPE konmon_credentials_failed gauge\n"+
			"konmon_credentials_failed %d\n", failed)
	}
	if readyz != nil {
		failed := 0
		if readyz.Err() != nil {
			failed = 1
		}
		_, _ = fmt.Fprintf(w, "# HELP konmon_apiserver_readyz_failed 1 if /readyz of the API server could not be read in the last try "+
			"(forbidden, or not answered by an API server): apiserver-not-ready keeps its findings. 0 if it worked or was not read yet.\n"+
			"# TYPE konmon_apiserver_readyz_failed gauge\n"+
			"konmon_apiserver_readyz_failed %d\n", failed)
	}
	if volumes == nil {
		return
	}
	_, _ = fmt.Fprint(w, "# HELP konmon_volume_stats_failed_node Nodes whose kubelet summary API could not be read in the last try: "+
		"the usage of their volumes is not checked. node=\"\" if the Nodes could not be listed. Always 1.\n"+
		"# TYPE konmon_volume_stats_failed_node gauge\n")
	for _, n := range slices.Sorted(maps.Keys(volumes.Failed())) {
		_, _ = fmt.Fprintf(w, "konmon_volume_stats_failed_node{node=\"%s\"} 1\n", labelValue(n))
	}
}

// labelValue escapes a Prometheus label value: only \\, " and newline.
var labelValue = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace

// evaluatedRecently: an evaluation finished, and the last one is less than
// three intervals (plus a minute for a slow one) ago.
func evaluatedRecently(last, now time.Time, evalInterval time.Duration) bool {
	return !last.IsZero() && now.Sub(last) < 3*evalInterval+time.Minute
}

func probeResponse(w http.ResponseWriter, ok bool, last time.Time) {
	if !ok {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, "last evaluation: %s\n", formatTime(last))
		return
	}
	_, _ = fmt.Fprintf(w, "ok, last evaluation: %s\n", formatTime(last))
}

// secretsRecipients parses --secrets-age-recipient and
// --secrets-age-recipients-file: post-quantum age public keys (none: off).
func secretsRecipients(keys []string, file string) ([]age.Recipient, error) {
	var result []age.Recipient
	for _, k := range keys {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(k)), "AGE-SECRET-KEY-") {
			return nil, errors.New("--secrets-age-recipient: that is an identity (a private key): give its public key (age1..., age-keygen -y)")
		}
		k = strings.TrimSpace(k)
		if !strings.HasPrefix(k, "age1pq1") {
			return nil, errors.New("--secrets-age-recipient: a post-quantum public key (age1pq1..., age-keygen -pq) is needed: " +
				"the data is kept for long, and X25519 keys (age1...) are not safe against future quantum computers")
		}
		r, err := age.ParseHybridRecipient(k)
		if err != nil {
			return nil, fmt.Errorf("--secrets-age-recipient: %w", err)
		}
		result = append(result, r)
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("--secrets-age-recipients-file: %w", err)
		}
		if strings.Contains(strings.ToUpper(string(b)), "AGE-SECRET-KEY-") {
			return nil, fmt.Errorf("--secrets-age-recipients-file %s: holds an identity (a private key): give public keys only (age-keygen -y)", file)
		}
		rs, err := age.ParsePostQuantumRecipients(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("--secrets-age-recipients-file %s: %w", file, err)
		}
		result = append(result, rs...)
	}
	return result, nil
}

// alertDocs are the description and runbook_url annotations of the alerts
// of each check.
func alertDocs(e *checks.Engine) map[string]alertmanager.CheckDoc {
	docs := map[string]alertmanager.CheckDoc{}
	for _, d := range e.AllChecks() {
		docs[d.Name] = alertmanager.CheckDoc{Description: d.Description(), RunbookURL: d.PageURL(buildVersion())}
	}
	return docs
}
