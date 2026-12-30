package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/metadata"
	"k8s.io/klog/v2"

	"github.com/guettli/konmon/internal/apihealth"
	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/credentials"
	"github.com/guettli/konmon/internal/monitor"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
	"github.com/guettli/konmon/internal/volumestats"
	"github.com/guettli/konmon/internal/watch"
)

// checkOptions are the flags of commands which list the cluster once and
// run the checks: check and triage.
type checkOptions struct {
	kube          kubeFlags
	checks        checkFlags
	filter        findingFilter
	useDB         bool
	historyWindow time.Duration
	// ignoreYounger and ignoreOlder: a duration or an RFC3339 timestamp.
	ignoreYounger, ignoreOlder string
}

func (o *checkOptions) register(f *pflag.FlagSet) {
	o.kube.register(f)
	o.checks.register(f)
	o.filter.register(f)
	f.Lookup("namespace").Usage += " A type which may not be listed in all namespaces (RBAC) is listed in each of them, if there is no glob pattern."
	f.BoolVar(&o.useDB, "use-db", false, "Read condition history, the reboots of Nodes and the usage history for checks from --db.")
	f.DurationVar(&o.historyWindow, "history-window", 24*time.Hour, "How much condition history checks can see.")
	f.StringVar(&o.ignoreYounger, "ignore-younger-than", "",
		"Hide findings whose problem started more recently than this: a duration (5m: started in the last 5 minutes) or an RFC3339 timestamp. Findings without a start time (e.g. a missing resource request) are always shown.")
	f.StringVar(&o.ignoreOlder, "ignore-older-than", "",
		"Hide findings whose problem started before this: a duration (24h: unchanged for a day) or an RFC3339 timestamp. Combine with --ignore-younger-than for a time window.")
}

// validate checks the flags of the finding filter and --history-window.
func (o *checkOptions) validate() error {
	if err := o.filter.validate(); err != nil {
		return err
	}
	return notNegative(flagValue{"--history-window", o.historyWindow})
}

// ageWindow returns the start times outside of which findings are hidden.
// Zero: no limit.
func (o *checkOptions) ageWindow(now time.Time) (notBefore, notAfter time.Time, err error) {
	for _, s := range []string{o.ignoreOlder, o.ignoreYounger} {
		if strings.HasPrefix(s, "-") {
			return notBefore, notAfter, fmt.Errorf("%q: the duration must be positive", s)
		}
	}
	if notBefore, err = parseTime(o.ignoreOlder, now); err != nil {
		return notBefore, notAfter, fmt.Errorf("--ignore-older-than: %w", err)
	}
	if notAfter, err = parseTime(o.ignoreYounger, now); err != nil {
		return notBefore, notAfter, fmt.Errorf("--ignore-younger-than: %w", err)
	}
	return notBefore, notAfter, nil
}

// inAgeWindow reports whether a finding is not hidden by
// --ignore-younger-than and --ignore-older-than.
func inAgeWindow(f *checks.Finding, notBefore, notAfter time.Time) bool {
	if f.Check == checks.ErrorCheck || f.Since.IsZero() {
		return true
	}
	if !notBefore.IsZero() && f.Since.Before(notBefore) {
		return false
	}
	if !notAfter.IsZero() && f.Since.After(notAfter) {
		return false
	}
	return true
}

// checkLoop are the flags of 'konmon check' which repeat it.
type checkLoop struct {
	while    string
	repeat   bool
	interval time.Duration
	timeout  time.Duration
	name     string
	retries  int
	// unusedRules lists the rules to clean up; failUnused also exits 4.
	unusedRules, failUnused bool
	expiringWithin          string
	within                  time.Duration // parsed expiringWithin
}

func (l *checkLoop) register(f *pflag.FlagSet) {
	f.StringVar(&l.while, "while", "",
		"Repeat while a warning or critical finding matches this regular expression, then exit 0. It is matched against the line as shown (with -o wide: resource.group). Only matching findings are shown. '.' waits until there are no warning or critical findings.")
	f.BoolVar(&l.repeat, "repeat", false, "Repeat forever (until Ctrl-C).")
	f.DurationVar(&l.interval, "interval", 15*time.Second, "With --while or --repeat: pause between two runs.")
	f.DurationVar(&l.timeout, "timeout", 0, "Give up after this time, exit code 3. 0: no limit.")
	f.StringVar(&l.name, "name", "", "Text for the summary line, to tell several terminals apart.")
	f.IntVar(&l.retries, "retry-count", 5,
		"Network errors before the first successful run: retry this often, a second apart. Later runs of --repeat and --while retry forever. 0: retry forever.")
}

// registerUnusedRules registers --unused-rules and its flags: only on
// 'konmon check', a check name (orphaned) rules them out.
func (l *checkLoop) registerUnusedRules(f *pflag.FlagSet) {
	f.BoolVar(&l.unusedRules, "unused-rules", false,
		"After the findings, list the rules of --config and --ignore-finding-regex which match no finding of this run (the problem may be gone), which expired, or which expire within --expiring-within: delete or renew them. "+
			"Give the flags of the deployed konmon (--config, --exclude-namespace, --disable-check, ...): a rule for a namespace or check this run leaves out looks unused. Not with --namespace, check names, --repeat or --while.")
	f.BoolVar(&l.failUnused, "fail-on-unused-rules", false, "Like --unused-rules, and exit 4 if it lists a rule (not one whose checks got no data), unless there is a reason for exit 1 or 2. For CI. With the default --expiring-within, a gate fails 14 days before a rule expires; --expiring-within 0d does not.")
	f.StringVar(&l.expiringWithin, "expiring-within", "14d", "With --unused-rules: list the rules which expire within this time, as days (14d) or a duration (12h). 0d: none.")
}

var checkLoopOpts checkLoop

var checkOpts checkOptions

// exitError ends konmon with a code, without printing an error.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit %d", int(e)) }

const (
	// errFindings: there are findings which alert (warning, critical), or
	// findings of a check named as an argument.
	errFindings = exitError(1)
	// errIncomplete: no findings, but not everything could be checked.
	errIncomplete = exitError(2)
	// errCheckFailed: the check could not run (bad flags, no cluster).
	errCheckFailed = exitError(3)
	// errUnusedRules: --fail-on-unused-rules listed a rule.
	errUnusedRules = exitError(4)
	// errInterrupted: Ctrl-C or SIGTERM.
	errInterrupted = exitError(130)
)

var checkCmd = &cobra.Command{
	Use:   "check [CHECK...]",
	Short: "Run all checks once and print the findings",
	Long: `List all objects of the cluster once, run the checks and print the
findings, like check-conditions does. Nothing is stored. Severities are
like log levels: crit (critical) and warn (warning) alert in 'konmon run',
info (best practice) never alerts and is hidden unless --min-severity info.
Each line starts with its level: INFO, GUESS (a condition of a type konmon
does not know whether True or False is healthy for: shown, never alerts,
not counted for exit code 1 unless the check is named; 'konmon triage'
teaches it), UNKNOWN (a condition whose status is Unknown), WARN, CRIT,
in that order, so the most severe come last.

With CHECK arguments (names, glob patterns allowed) only these checks run,
and only the resource types they need are listed. A check which is off by
default runs if an argument is its name ('konmon checks list --all' shows
them); a glob pattern does not turn it on.

Exit codes: 0 no such findings as for 1; 1 warning or critical findings,
or any finding of a check named as an argument (of the findings shown:
with --min-severity crit, warnings do not count); 2 no such findings, but some
resource types or API groups could not be listed (other than forbidden
ones, which are printed); 3 konmon could not check (invalid flags, cluster
not reachable, --timeout); 4 with --fail-on-unused-rules, no reason for
1 or 2, but rules to clean up. A glob pattern does not name a check: 'konmon
check orphaned' exits 1 on orphans (a CI gate), 'konmon check' and
'konmon check "*"' do not. When the output goes to a file or a pipe,
a line on stderr says why the exit code is 1, 2 or 4.

--unused-rules lists the ignore and acknowledged rules of the config files
which match no finding of this run: the problem may be gone, or it comes
back from time to time; check, then delete them. And the rules which
expired, or expire within --expiring-within: renew them ('konmon triage'
asks again about their findings) or let them go. A rule only for checks
which got no data (without --use-db, metrics-server, the kubelets, Secrets)
is listed as not known, and does not count for exit 4. Run it with the
--config and the flags of the deployed 'konmon run'.

--repeat runs the check again and again, --while until no warning or
critical finding matches a regular expression: 'konmon check --while StillProvisioning;
music' plays music once the condition is gone. In both, network errors
are printed and retried.

Checks which use condition history need --use-db: the history is read from
the database of a running 'konmon run' (--db).

Examples:
  konmon check --context prod
  konmon check -n my-app --min-severity info   # also best practice
  konmon check conditions 'pod-*'
  konmon check orphaned -n my-app   # exit code 1 if there are orphans (= konmon orphaned)
  konmon check -o json | jq '.findings[] | select(.severity == "critical")'
  konmon check -o wide   # resource.group, as in ignore rules
  konmon check --while . --timeout 10m   # wait until healthy
  konmon check --repeat --ignore-younger-than 5m
  konmon check --config konmon.yaml --fail-on-unused-rules   # CI: a rule which hides nothing`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return check(cmd.Context(), cmd, args)
	},
}

func init() {
	checkOpts.register(checkCmd.Flags())
	checkLoopOpts.register(checkCmd.Flags())
	checkLoopOpts.registerUnusedRules(checkCmd.Flags())
	rootCmd.AddCommand(checkCmd)
}

// checkRun is the result of listing the cluster once and running the checks.
type checkRun struct {
	engine    *checks.Engine
	ignore    *ignorer
	listed    *watch.ListResult
	result    *checks.Result
	available int
	now       time.Time
	// findings pass the filter and are not ignored.
	findings []*checks.Finding
	ignored  int
	// hidden are the findings --min-severity hides (not counting ignored
	// ones).
	hidden int
	// uncovered: per cause, the checks and objects in --namespace they could
	// not check because they read a type in a namespace which could not be
	// listed, or the stats of a kubelet which could not be asked.
	uncovered []string
	// noData: per data source a check can use (the uses of the check),
	// why konmon could not get it or got only a part.
	noData map[string]string
}

// runChecks lists the cluster and runs the checks, like 'konmon check'.
func runChecks(ctx context.Context, o *checkOptions, only []string) (*checkRun, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	if _, _, err := o.ageWindow(time.Now()); err != nil {
		return nil, err
	}
	log, err := newLogger()
	if err != nil {
		return nil, err
	}
	klog.SetSlogLogger(log)
	engine, _, err := o.checks.engine(log, only)
	if err != nil {
		return nil, err
	}
	ignore, err := o.checks.ignorer()
	if err != nil {
		return nil, err
	}
	config, dyn, disc, err := o.kube.clients()
	if err != nil {
		return nil, err
	}
	meta, err := metadata.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	w := &watch.Watcher{
		Dynamic: dyn, Metadata: meta, MetadataOnly: checks.MetadataOnly, Discovery: disc,
		Include: engine.Watch, Log: log, Namespaces: o.filter.plainNamespaces(),
	}
	warnUnserved(engine, disc, log)
	listed, err := w.ListOnce(ctx)
	if err != nil {
		return nil, err
	}
	var snapItems []checks.Item
	for _, it := range listed.Items {
		if ns := it.Obj.GetNamespace(); ns != "" && matchGlob(ns, o.checks.excludeNamespaces) {
			continue
		}
		snapItems = append(snapItems, checks.Item{GVR: it.GVR, Obj: it.Obj})
	}

	var hist checks.History
	now := time.Now()
	noData := map[string]string{}
	if !o.useDB {
		for _, source := range []string{"history", "node-boots", "usage-history"} {
			noData[source] = "needs --use-db"
		}
	}
	if engine.UsesHistory() {
		if !o.useDB {
			log.Warn("some checks use condition history; without --use-db they fail")
		} else {
			st, err := store.OpenExisting(ctx, dbPath)
			if err != nil {
				return nil, err
			}
			defer func() { _ = st.Close() }()
			rows, err := st.ConditionHistorySince(ctx, now.Add(-o.historyWindow))
			if err != nil {
				return nil, err
			}
			hist = monitor.StoreHistory(rows)
		}
	}

	snap := checks.NewSnapshot(snapItems, listed.Available)
	if engine.UsesNodeBoots() && o.useDB {
		if err := func() error {
			st, err := store.OpenExisting(ctx, dbPath)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			boots, err := st.NodeBoots(ctx)
			if err != nil {
				return err
			}
			snap.SetNodeReboots(monitor.NodeReboots(boots, snapItems))
			return nil
		}(); err != nil {
			log.Warn("cannot read the reboots of Nodes from the database", "err", err)
			noData["node-boots"] = "the database could not be read"
		}
	}
	if engine.UsesUsageHistory() && o.useDB {
		if err := func() error {
			st, err := store.OpenExisting(ctx, dbPath)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			buckets, err := st.Usage(ctx, time.Now().Add(-checks.UsageHistoryWindow), "")
			if errors.Is(err, store.ErrNoUsage) {
				// An old database: no history, ctx.usageHistory returns null.
				return nil
			}
			if err != nil {
				return err
			}
			snap.SetUsageHistory(usage.History(buckets))
			return nil
		}(); err != nil {
			log.Warn("cannot read the usage history from the database", "err", err)
			noData["usage-history"] = "the database could not be read"
			snap.SetUsageHistoryFailed()
		}
	}
	if engine.UsesAPIServerReadyz() {
		if r, err := apihealth.Read(ctx, disc.RESTClient(), time.Now()); err == nil {
			snap.SetAPIServerReadyz(r)
		} else {
			log.Warn("cannot read the readiness of the API server (/readyz); apiserver-not-ready does not check", "err", err)
			noData["apiserver-readyz"] = "/readyz could not be read"
		}
	}
	if engine.UsesServerVersion() {
		if v, err := disc.ServerVersion(); err == nil {
			snap.SetServerVersions([]string{v.GitVersion})
		} else {
			log.Warn("cannot read the version of the API server", "err", err)
			noData["server-version"] = "the version could not be read"
		}
	}
	for gvr, namespaces := range listed.PerNamespace {
		snap.SetPartial(gvr.GroupResource(), namespaces)
	}
	// Plain -n: only those namespaces are listed; with a glob all are,
	// and the findings are filtered.
	snap.SetSkippedNamespaces(skipNamespace(o.filter.plainNamespaces(), o.checks.excludeNamespaces))
	// The kubelets are asked only if there is a PVC or Node to check: every
	// summary holds the stats of all containers of the Node.
	pvcs, nodes := schema.GroupResource{Resource: "persistentvolumeclaims"}, schema.GroupResource{Resource: "nodes"}
	if engine.UsesVolumeStats() && slices.ContainsFunc(snapItems, func(it checks.Item) bool {
		return it.GVR.GroupResource() == pvcs || it.GVR.GroupResource() == nodes
	}) {
		core, err := corev1client.NewForConfig(config)
		if err != nil {
			return nil, err
		}
		c := &volumestats.Collector{Client: core.RESTClient(), MaxAge: time.Hour}
		updateVolumeStats(ctx, c, core, defaultVolumeStatsNodeSelector, map[string]bool{}, log)
		v, complete := c.Stats(now)
		if v != nil {
			snap.SetVolumeStats(v, complete)
		}
		d, disksComplete := c.NodeDisks(now)
		if d != nil {
			snap.SetNodeDisks(d, disksComplete)
		}
		if v == nil || d == nil || !complete || !disksComplete {
			noData["volume-stats"] = "not every kubelet could be asked"
		}
	}
	secretsGR := schema.GroupResource{Resource: "secrets"}
	if engine.UsesCredentials() && slices.ContainsFunc(snapItems, func(it checks.Item) bool { return it.GVR.GroupResource() == secretsGR }) {
		core, err := corev1client.NewForConfig(config)
		if err != nil {
			return nil, err
		}
		// With -n only those namespaces: RBAC may allow no more.
		c := &credentials.Collector{
			Client: core, Namespaces: o.filter.plainNamespaces(),
			Skip: skipNamespace(o.filter.namespaces, o.checks.excludeNamespaces), MaxAge: time.Hour,
		}
		if err := c.Update(ctx, now); err != nil {
			log.Warn("cannot read Secrets (needs list on secrets); the certificates and tokens in Secrets are not checked", "err", err)
		}
		creds, complete := c.Credentials(now)
		if creds != nil {
			snap.SetCredentials(creds, complete)
		}
		if creds == nil || !complete {
			noData["credentials"] = "not every Secret could be read"
		}
	}
	podsGR := schema.GroupResource{Resource: "pods"}
	if engine.UsesContainerUsage() && slices.ContainsFunc(snapItems, func(it checks.Item) bool { return it.GVR.GroupResource() == podsGR }) {
		l := &usage.Latest{MaxAge: time.Hour}
		// With -n only those namespaces: RBAC may allow no more.
		namespaces := o.filter.plainNamespaces()
		if len(namespaces) == 0 {
			namespaces = []string{""}
		}
		var all []checks.PodUsage
		var err error
		for _, ns := range namespaces {
			var list []checks.PodUsage
			if list, err = usage.List(ctx, dyn, ns); err != nil {
				break
			}
			all = append(all, list...)
		}
		switch {
		case apierrors.IsNotFound(err):
			log.Warn("metrics API (metrics.k8s.io) not available, install metrics-server; the memory use of containers is not checked")
			l.Unavailable()
			noData["container-usage"] = "the metrics API (metrics-server) is not installed"
		case err != nil:
			log.Warn("cannot read container usage from the metrics API (metrics-server); the memory use of containers is not checked", "err", err)
			l.Failed(err)
		default:
			l.Set(all, now)
		}
		u, complete := l.Usage(now)
		if u != nil {
			snap.SetContainerUsage(u, complete)
		}
		if _, set := noData["container-usage"]; !set && (u == nil || !complete) {
			noData["container-usage"] = "the metrics API (metrics-server) could not be read"
		}
	}
	res, err := engine.Evaluate(ctx, snap, hist, now)
	if err != nil {
		return nil, err
	}
	ignore.warnExpired(log, now)
	notBefore, notAfter, err := o.ageWindow(now)
	if err != nil {
		return nil, err
	}
	run := &checkRun{
		engine: engine, ignore: ignore, listed: listed, result: res, available: len(listed.Available), now: now,
		uncovered: uncoveredNotes(res.Failures, o.filter.namespaces), noData: noData,
	}
	for i := range res.Findings {
		f := &res.Findings[i]
		if !o.filter.matchExceptSeverity(f) || !inAgeWindow(f, notBefore, notAfter) {
			continue
		}
		// Ignored first, like 'konmon findings': the number of ignored
		// findings does not depend on --min-severity.
		if ignore.ignored(f, now) != "" {
			run.ignored++
			continue
		}
		if o.filter.belowMin(f, only) {
			run.hidden++
			continue
		}
		run.findings = append(run.findings, f)
	}
	return run, nil
}

func check(ctx context.Context, cmd *cobra.Command, only []string) error {
	l := &checkLoopOpts
	var while *regexp.Regexp
	if l.while != "" {
		var err error
		if while, err = regexp.Compile(l.while); err != nil {
			return fmt.Errorf("--while: %w", err)
		}
	}
	if l.interval <= 0 {
		return errors.New("--interval must be positive")
	}
	if l.retries < 0 {
		return errors.New("--retry-count must not be negative")
	}
	if err := notNegative(flagValue{"--timeout", l.timeout}); err != nil {
		return err
	}
	if err := l.validateUnusedRules(only, checkOpts.filter.namespaces); err != nil {
		return err
	}
	if err := checkOpts.filter.validate(); err != nil {
		return err
	}
	if _, _, err := checkOpts.ageWindow(time.Now()); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	runCtx := ctx
	if l.timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, l.timeout)
		defer cancel()
	}
	out := cmd.OutOrStdout()
	if checkOpts.filter.output != "json" {
		cluster, kubeconfig := checkOpts.kube.describe()
		_, _ = fmt.Fprintf(out, "Cluster:    %s\nKubeconfig: %s\n\n", cluster, kubeconfig)
	}
	var notes checkNotes
	once := func(ctx context.Context) (bool, error) { return checkOnce(ctx, cmd, only, while, &notes) }
	var err error
	if while == nil && !l.repeat {
		err = retryCheck(runCtx, cmd.ErrOrStderr(), l.retries, time.Second, once)
	} else {
		err = repeatCheck(runCtx, cmd.ErrOrStderr(), l.interval, while != nil, func(ctx context.Context) (bool, error) {
			var matched bool
			err := retryCheck(ctx, cmd.ErrOrStderr(), l.retries, time.Second, func(ctx context.Context) (bool, error) {
				var err error
				matched, err = once(ctx)
				return matched, err
			})
			return matched, err
		})
	}
	switch {
	case ctx.Err() != nil:
		return errInterrupted
	case runCtx.Err() != nil:
		return fmt.Errorf("timeout after %s", l.timeout)
	}
	// Into a file or pipe the findings are not seen: say why the exit
	// code is not 0 (stderr, not part of the output). --repeat and --while
	// do not end with these.
	if !isTerminal(out) {
		switch {
		case errors.Is(err, errFindings) && len(only) > 0:
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cmd.CommandPath()+": exit code 1: there are findings (see the output).")
		case errors.Is(err, errFindings):
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cmd.CommandPath()+": exit code 1: there are warning or critical findings (see the output).")
		case errors.Is(err, errIncomplete):
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cmd.CommandPath()+": exit code 2: some resource types or API groups could not be listed (see the output).")
		case errors.Is(err, errUnusedRules):
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cmd.CommandPath()+": exit code 4: there are rules to clean up (see the output).")
		}
	}
	return err
}

// validateUnusedRules checks --unused-rules and the flags it needs: a
// rule is unused only if it matches nothing in the whole run.
func (l *checkLoop) validateUnusedRules(only, namespaces []string) error {
	l.unusedRules = l.unusedRules || l.failUnused
	if !l.unusedRules {
		return nil
	}
	within, err := parseWithin(l.expiringWithin)
	if err != nil {
		return fmt.Errorf("--expiring-within: %w", err)
	}
	l.within = within
	for _, c := range []struct {
		set  bool
		flag string
	}{{len(namespaces) > 0, "--namespace"}, {len(only) > 0, "check names"}, {l.repeat, "--repeat"}, {l.while != "", "--while"}} {
		if c.set {
			return fmt.Errorf("--unused-rules needs a run of all checks in all namespaces: not with %s", c.flag)
		}
	}
	return nil
}

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// retryCheck calls once, and again on network errors, up to retries times
// (0: forever).
func retryCheck(ctx context.Context, msg io.Writer, retries int, pause time.Duration, once func(context.Context) (bool, error)) error {
	for i := 1; ; i++ {
		_, err := once(ctx)
		if err == nil || !transient(err) || ctx.Err() != nil || (retries > 0 && i > retries) {
			return err
		}
		_, _ = fmt.Fprintf(msg, "Error: %v. Trying again (%d).\n", err, i)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// transient reports whether an error may go away by itself: the network,
// or an API server which restarts.
func transient(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		apierrors.IsServiceUnavailable(err) || apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) ||
		apierrors.IsTooManyRequests(err)
}

// repeatCheck calls once until it reports no match (with while) or ctx
// ends. After a successful run errors are printed and it goes on; before,
// they end it: a wrong flag at once. A run which could not list
// everything never ends --while: what it waits for may be in the rest.
func repeatCheck(ctx context.Context, msg io.Writer, interval time.Duration, while bool, once func(context.Context) (bool, error)) error {
	start := time.Now()
	succeeded := false
	for {
		matched, err := once(ctx)
		incomplete := errors.Is(err, errIncomplete)
		if errors.Is(err, errFindings) || incomplete {
			err = nil
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			if !succeeded {
				return err
			}
			_, _ = fmt.Fprintf(msg, "Error: %v. Trying again.\n", err)
		case while && incomplete:
			succeeded = true
			_, _ = fmt.Fprintln(msg, "Not everything could be listed, so --while goes on.")
		case while && !matched:
			_, _ = fmt.Fprintln(msg, "No warning or critical finding matches --while. Done.")
			return nil
		default:
			succeeded = true
		}
		_, _ = fmt.Fprintf(msg, "Next run in %s (running for %s).\n\n", interval, time.Since(start).Round(time.Second))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// uncoveredNotes describes the failures of checks which read a type in
// a namespace whose objects could not be listed, or data konmon could not
// get (the stats of a kubelet), for objects in namespaces (outside of them
// nothing is shown anyway): one note per cause, naming the checks.
func uncoveredNotes(failures []checks.Failure, namespaces []string) []string {
	type perCheck struct {
		check   string
		objects []string
	}
	byCause := map[string][]*perCheck{}
	for _, f := range failures {
		ns, _, _ := strings.Cut(f.Object, "/")
		if !f.Uncovered || (len(namespaces) > 0 && !slices.Contains(namespaces, ns)) {
			continue
		}
		cause := f.Err.Error()
		i := slices.IndexFunc(byCause[cause], func(c *perCheck) bool { return c.check == f.Check })
		if i < 0 {
			byCause[cause] = append(byCause[cause], &perCheck{check: f.Check})
			i = len(byCause[cause]) - 1
		}
		c := byCause[cause][i]
		c.objects = append(c.objects, strings.TrimPrefix(f.Object, "/"))
	}
	notes := make([]string, 0, len(byCause))
	for cause, cs := range byCause {
		slices.SortFunc(cs, func(a, b *perCheck) int { return strings.Compare(a.check, b.check) })
		parts := make([]string, 0, len(cs))
		for _, c := range cs {
			parts = append(parts, fmt.Sprintf("%s (%s, e.g. %s)", c.check, plural(len(c.objects), "object"), c.objects[0]))
		}
		notes = append(notes, fmt.Sprintf("%s: %s", cause, strings.Join(parts, ", ")))
	}
	slices.Sort(notes)
	return notes
}

// listing is what could not be listed, for the output.
type listing struct {
	notAllowed []string // sorted
	// perNamespace: types which may not be listed in all namespaces, and
	// the namespaces of --namespace they were listed in.
	perNamespace map[string][]string
	forbiddenIn  map[string][]string // namespace → sorted types
	notChecked   []string
}

func describeListing(listed *watch.ListResult) listing {
	l := listing{
		notAllowed:   make([]string, 0, len(listed.Forbidden)),
		perNamespace: map[string][]string{},
		forbiddenIn:  map[string][]string{},
		notChecked:   make([]string, 0, len(listed.Failed)),
	}
	for _, gvr := range listed.Forbidden {
		l.notAllowed = append(l.notAllowed, checks.FormatResource(gvr.GroupResource()))
	}
	slices.Sort(l.notAllowed)
	for gvr, namespaces := range listed.PerNamespace {
		l.perNamespace[checks.FormatResource(gvr.GroupResource())] = namespaces
	}
	for ns, gvrs := range listed.ForbiddenIn {
		for _, gvr := range gvrs {
			l.forbiddenIn[ns] = append(l.forbiddenIn[ns], checks.FormatResource(gvr.GroupResource()))
		}
		slices.Sort(l.forbiddenIn[ns])
	}
	for _, err := range listed.Failed {
		l.notChecked = append(l.notChecked, err.Error())
	}
	return l
}

// partial reports whether some objects could not be listed.
func (l listing) partial() bool {
	return len(l.notAllowed) > 0 || len(l.perNamespace) > 0 || len(l.forbiddenIn) > 0 || len(l.notChecked) > 0
}

// notes are the sorted text lines about types which may not be listed and
// the objects which could not be checked because of that.
func (l listing) notes(uncovered []string) []string {
	var lines []string
	if len(l.notAllowed) > 0 {
		lines = append(lines, "Not allowed to list: "+strings.Join(l.notAllowed, ", "))
	}
	byNamespaces := map[string][]string{}
	for r, namespaces := range l.perNamespace {
		k := strings.Join(namespaces, ", ")
		byNamespaces[k] = append(byNamespaces[k], r)
	}
	for namespaces, types := range byNamespaces {
		lines = append(lines, fmt.Sprintf("Not allowed to list in all namespaces, listed in %s only: %s", namespaces, joinSorted(types)))
	}
	for ns, types := range l.forbiddenIn {
		lines = append(lines, fmt.Sprintf("Not allowed to list in namespace %s: %s", ns, strings.Join(types, ", ")))
	}
	for _, s := range uncovered {
		lines = append(lines, "Not checked because "+s)
	}
	slices.Sort(lines)
	return lines
}

// checkNotes are the notes about the listing which were printed: in a
// loop they are printed again only when they change.
type checkNotes struct {
	printed map[string]bool
}

// print prints the notes which were not printed by the last run.
func (n *checkNotes) print(w io.Writer, notes []string) {
	printed := make(map[string]bool, len(notes))
	for _, s := range notes {
		if !n.printed[s] {
			_, _ = fmt.Fprintln(w, s)
		}
		printed[s] = true
	}
	n.printed = printed
}

// checkOnce lists the cluster, runs the checks and prints the findings.
// With while, only warning and critical findings matching it are shown, and matched
// reports whether there was one.
func checkOnce(ctx context.Context, cmd *cobra.Command, only []string, while *regexp.Regexp, notes *checkNotes) (matched bool, err error) {
	start := time.Now()
	run, err := runChecks(ctx, &checkOpts, only)
	if err != nil {
		return false, err
	}
	engine, res, listed, now, ignored := run.engine, run.result, run.listed, run.now, run.ignored
	available := listed.Available
	shown := make([]shownFinding, 0, len(run.findings))
	for _, f := range run.findings {
		line := checkOpts.filter.line(f, now)
		if while != nil {
			if !checks.Alerts(f.Severity) || !slices.ContainsFunc(whileLines(f, line), while.MatchString) {
				continue
			}
			matched = true
		}
		shown = append(shown, shownFinding{finding: f, line: line})
	}
	l := describeListing(listed)
	took := time.Since(start)
	var problems []ruleProblem
	if checkLoopOpts.unusedRules {
		enabled := make([]string, 0, len(engine.Checks()))
		for _, d := range engine.Checks() {
			enabled = append(enabled, d.Name)
		}
		problems = run.ignore.ruleProblems(res.Findings, now, checkLoopOpts.within, enabled, checksWithoutData(engine.Checks(), run.noData))
	}

	out := cmd.OutOrStdout()
	if checkOpts.filter.output == "json" {
		result := checkResult{
			Findings: []jsonFinding{}, NotAllowed: l.notAllowed, NotChecked: l.notChecked,
			PerNamespace: l.perNamespace, ForbiddenIn: l.forbiddenIn, NotCovered: append([]string{}, run.uncovered...),
			Objects: res.Objects, Types: len(available), Checks: len(engine.Checks()), DurationMS: took.Milliseconds(),
			Ignored: ignored, Hidden: run.hidden,
		}
		if checkLoopOpts.unusedRules {
			result.RuleProblems = append([]ruleProblem{}, problems...)
		}
		for _, s := range shown {
			result.Findings = append(result.Findings, toJSONFinding(s.finding))
		}
		sortJSONFindings(result.Findings)
		if err := writeJSON(out, result); err != nil {
			return false, err
		}
	} else {
		lc := printFindingLines(out, shown, checkOpts.filter.grouped(), now)
		notes.print(out, l.notes(run.uncovered))
		for _, s := range l.notChecked {
			_, _ = fmt.Fprintf(out, "Not checked: %s\n", s)
		}
		counts := checkOpts.filter.countText(lc, run.hidden)
		if while != nil {
			counts = plural(lc.alerting, "finding") + " matching --while"
		}
		name := ""
		if checkLoopOpts.name != "" {
			name = " (" + checkLoopOpts.name + ")"
		}
		_, _ = fmt.Fprintf(out, "%s Checked %s of %s with %s in %s: %s.%s\n", now.Format(time.TimeOnly),
			plural(res.Objects, "object"), plural(len(available), "type"), plural(len(engine.Checks()), "check"), took.Round(time.Millisecond),
			counts+ignoredText(ignored), name)
		if checkLoopOpts.unusedRules {
			printRuleProblems(out, problems, run.ignore.rules(), checkLoopOpts.within, l.partial() || len(run.uncovered) > 0)
		}
		// stderr: not part of the output which scripts read.
		if lc.guessed > 0 {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "GUESS: konmon does not know whether True or False is healthy for these condition types; "+
				"they do not alert. 'konmon triage' teaches it in your config; 'konmon report false-positive' tells the maintainers.")
		} else if slices.ContainsFunc(shown, func(s shownFinding) bool { return s.finding.Check == "conditions" }) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "A finding is wrong? 'konmon triage' fixes it in your config; 'konmon report false-positive' tells the maintainers.")
		}
	}
	if slices.ContainsFunc(shown, func(s shownFinding) bool { return failing(s.finding, only) }) {
		return matched, errFindings
	}
	if len(listed.Failed) > 0 {
		// Do not report "healthy" for a cluster which was only partly checked.
		return matched, errIncomplete
	}
	if checkLoopOpts.failUnused && slices.ContainsFunc(problems, ruleProblem.counts) {
		return matched, errUnusedRules
	}
	return matched, nil
}

// printRuleProblems prints the report of --unused-rules.
func printRuleProblems(w io.Writer, problems []ruleProblem, rules int, within time.Duration, incomplete bool) {
	if len(problems) == 0 {
		if rules == 0 {
			_, _ = fmt.Fprintln(w, "Rules: none (--config, --ignore-finding-regex).")
		} else {
			text := fmt.Sprintf("Rules: all %d match a finding of this run", rules)
			if rules == 1 {
				text = "Rules: the one rule matches a finding of this run"
			}
			if within > 0 {
				text += ", none expires within " + formatWithin(within)
			}
			_, _ = fmt.Fprintln(w, text+".")
		}
		return
	}
	_, _ = fmt.Fprintf(w, "Rules to clean up (%d of %d):\n", len(problems), rules)
	for _, p := range problems {
		_, _ = fmt.Fprintf(w, "  %s\n", p)
	}
	if !slices.ContainsFunc(problems, func(p ruleProblem) bool { return p.Problem == "unused" }) {
		return
	}
	if incomplete {
		_, _ = fmt.Fprintln(w, "Not everything could be listed or checked (see above): a rule for what is missing looks unused.")
	}
	_, _ = fmt.Fprintln(w, "A rule which matches nothing now may be for a problem which comes back from time to time (a nightly Job, a rollout): check before you delete it.")
}

// formatWithin is 14d or 12h0m0s.
func formatWithin(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
	return d.String()
}

// failing reports whether a finding makes 'konmon check' exit 1: a finding
// which alerts (warning, critical), or any finding of a check named as an
// argument. Like turning on a check which is off by default, a glob pattern
// does not count: 'konmon check orphaned' fails on orphans (info),
// 'konmon check "*"' only on warnings and critical findings.
func failing(f *checks.Finding, only []string) bool {
	return checks.Alerts(f.Severity) || slices.Contains(only, f.Check)
}

// whileLines are the texts --while is matched against: the line, and for
// grouped condition types (Failed/FailureTarget=True) the line of each
// type, so that "Failed=True" matches, like in check-conditions.
func whileLines(f *checks.Finding, line string) []string {
	lines := []string{line}
	// A pattern written for the quoted message of an older konmon.
	if legacy := f.LegacyMessage(); legacy != "" && strings.Contains(line, f.Message) {
		lines = append(lines, strings.Replace(line, f.Message, legacy, 1))
	}
	types := strings.Split(f.Condition, "/")
	if len(types) < 2 {
		return lines
	}
	merged := "Condition " + f.Condition + "="
	for _, l := range slices.Clone(lines) {
		for _, t := range types {
			lines = append(lines, strings.Replace(l, merged, "Condition "+t+"=", 1))
		}
	}
	return lines
}

// checkResult is the output of `check -o json`.
type checkResult struct {
	Findings []jsonFinding `json:"findings"`
	// NotAllowed are the resource types RBAC does not allow to list.
	NotAllowed []string `json:"notAllowed"`
	// PerNamespace: types which may not be listed in all namespaces, and
	// the namespaces of --namespace they were listed in.
	PerNamespace map[string][]string `json:"perNamespace"`
	// ForbiddenIn: namespaces of --namespace in which these types (of
	// PerNamespace) may not be listed.
	ForbiddenIn map[string][]string `json:"forbiddenIn"`
	// NotCovered: per cause, checks which could not check objects because
	// they read a type in a namespace which could not be listed, or the
	// stats of a kubelet which could not be asked.
	NotCovered []string `json:"notCovered"`
	// NotChecked are errors of resource types or API groups which could
	// not be listed.
	NotChecked []string `json:"notChecked"`
	// Ignored is the number of findings dropped by ignore rules.
	Ignored int `json:"ignored"`
	// Hidden is the number of findings --min-severity hid.
	Hidden int `json:"hidden"`
	// RuleProblems: with --unused-rules, the rules to clean up.
	RuleProblems []ruleProblem `json:"ruleProblems,omitzero"`
	Objects      int           `json:"objects"`
	Types        int           `json:"types"`
	Checks       int           `json:"checks"`
	DurationMS   int64         `json:"durationMs"`
}

func matchGlob(s string, patterns []string) bool {
	for _, p := range patterns {
		if ok, err := path.Match(p, s); err == nil && ok {
			return true
		}
	}
	return false
}
