package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	core "github.com/guettli/konmon/checks"
	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
)

// checkFlags are shared by `run` and `check`.
type checkFlags struct {
	configs           []string
	cfg               *config.Config // loaded from configs
	dirs              []string
	disabled          []string
	enabled           []string
	params            []string
	ignoreFindings    []string
	excludeNamespaces []string
	excludeResources  []string
	timeout           time.Duration
}

func (c *checkFlags) register(f *pflag.FlagSet) {
	f.StringArrayVar(&c.configs, "config", nil, "Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.")
	f.StringArrayVar(&c.dirs, "checks", nil, "Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.")
	f.StringSliceVar(&c.disabled, "disable-check", nil, "Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.")
	f.StringSliceVar(&c.enabled, "enable-check", nil, "Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.")
	f.StringArrayVar(&c.params, "check-param", nil, "Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.")
	f.StringArrayVar(&c.ignoreFindings, "ignore-finding-regex", nil, "Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.")
	f.StringSliceVar(&c.excludeNamespaces, "exclude-namespace", nil, "Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.")
	f.StringSliceVar(&c.excludeResources, "exclude-resource", []string{"leases.coordination.k8s.io", "endpointslices.discovery.k8s.io", "events.events.k8s.io"},
		"Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them.")
	f.DurationVar(&c.timeout, "check-timeout", time.Second, "Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this.")
}

// engine loads the core checks and the checks of --checks. only (glob
// patterns) keeps just these checks; empty keeps all.
func (c *checkFlags) engine(log *slog.Logger, only []string) (*checks.Engine, *checks.Files, error) {
	if _, err := globMatcher(c.excludeNamespaces); err != nil {
		return nil, nil, fmt.Errorf("--exclude-namespace: %w", err)
	}
	exclude, err := globMatcher(c.excludeResources)
	if err != nil {
		return nil, nil, fmt.Errorf("--exclude-resource: %w", err)
	}
	user := &checks.Files{Tests: map[string]*checks.TestFile{}}
	for _, dir := range c.dirs {
		files, err := checks.ReadFiles(os.DirFS(dir), dir)
		if err != nil {
			return nil, nil, fmt.Errorf("--checks %s: %w", dir, err)
		}
		user.Sources = append(user.Sources, files.Sources...)
		for p, tf := range files.Tests {
			user.Tests[p] = tf
		}
	}
	params := map[string]map[string]string{}
	for _, p := range c.params {
		key, value, ok := strings.Cut(p, "=")
		check, param, ok2 := strings.Cut(key, ".")
		if !ok || !ok2 || check == "" || param == "" {
			return nil, nil, fmt.Errorf("--check-param %q: want check.param=value", p)
		}
		if params[check] == nil {
			params[check] = map[string]string{}
		}
		params[check][param] = value
	}
	if err := notNegative(flagValue{"--check-timeout", c.timeout}); err != nil {
		return nil, nil, err
	}
	cfg, err := c.config()
	if err != nil {
		return nil, nil, err
	}
	if len(cfg.Conditions) > 0 {
		if _, set := params["conditions"]["rules"]; set {
			return nil, nil, errors.New("--check-param conditions.rules and a config file with conditions: use one of them")
		}
		rules, err := json.Marshal(cfg.Conditions)
		if err != nil {
			return nil, nil, err
		}
		if params["conditions"] == nil {
			params["conditions"] = map[string]string{}
		}
		params["conditions"]["rules"] = string(rules)
	}
	e, err := checks.Load(checks.CoreFiles().Sources, user.Sources, checks.Options{
		Disabled: c.disabled, Enable: c.enabled, Only: only, Params: params,
		Timeout: c.timeout, Exclude: exclude, Log: log,
	})
	if err != nil && len(cfg.Conditions) > 0 && strings.Contains(err.Error(), `has no param "rules"`) {
		return nil, nil, fmt.Errorf("%w: the config file has a conditions section, which is passed as param rules; "+
			"add it to your own conditions check (see 'konmon checks types' and the core checks/conditions.ts)", err)
	}
	if err != nil {
		return nil, nil, err
	}
	return e, user, nil
}

// config loads the files of --config once.
func (c *checkFlags) config() (*config.Config, error) {
	if c.cfg == nil {
		cfg, err := config.Load(c.configs)
		if err != nil {
			return nil, err
		}
		c.cfg = cfg
	}
	return c.cfg, nil
}

// ignorer combines the rules of --config and --ignore-finding-regex. It
// returns nil if there are none.
func (c *checkFlags) ignorer() (*ignorer, error) {
	cfg, err := c.config()
	if err != nil {
		return nil, err
	}
	ig := &ignorer{config: cfg}
	for _, s := range c.ignoreFindings {
		r, err := regexp.Compile(s)
		if err != nil {
			return nil, fmt.Errorf("invalid --ignore-finding-regex %q: %w", s, err)
		}
		ig.regexps = append(ig.regexps, r)
	}
	return ig, nil
}

// ignorer drops findings: rules of config files and --ignore-finding-regex.
type ignorer struct {
	config  *config.Config
	regexps []*regexp.Regexp
	warned  map[*config.IgnoreRule]bool // expired rules which were logged
}

// ignored returns the rule which drops the finding, or "".
func (ig *ignorer) ignored(f *checks.Finding, now time.Time) string {
	if r := ig.config.Ignored(f, now); r != nil {
		return r.Source
	}
	if f.Check == checks.ErrorCheck {
		return "" // a failing check is never hidden by a regex
	}
	for _, re := range ig.regexps {
		if regexMatches(re, f) {
			return "--ignore-finding-regex " + re.String()
		}
	}
	return ""
}

// regexMatches reports whether --ignore-finding-regex re matches the
// finding. LegacySubject: a regex written for the message of an older
// konmon.
func regexMatches(re *regexp.Regexp, f *checks.Finding) bool {
	return re.MatchString(f.Subject()) || (f.LegacySubject() != "" && re.MatchString(f.LegacySubject()))
}

// ruleProblem is a rule somebody should look at: it matches no finding of
// the run (the problem may be gone), it expired, or it expires soon. Or the
// checks it is for got no data: the run cannot tell whether it is used.
type ruleProblem struct {
	Source string `json:"source"`
	// Problem is unused, expired, expiring or unchecked.
	Problem string `json:"problem"`
	Until   string `json:"until,omitempty"`
	Comment string `json:"comment,omitempty"`
	// Reason: for unchecked, why the checks got no data; for unused, a hint
	// if no check of the run is one the rule is for.
	Reason string `json:"reason,omitempty"`
}

// counts reports whether the problem makes --fail-on-unused-rules exit 4.
func (p ruleProblem) counts() bool { return p.Problem != "unchecked" }

func (p ruleProblem) String() string {
	var s string
	switch p.Problem {
	case "unused":
		s = "matches no finding of this run" + p.Reason
	case "unchecked":
		s = "not known, its checks got no data: " + p.Reason
	case "expired":
		s = "expired, it matched until " + p.Until
	default:
		s = "expires soon, it matches until " + p.Until
	}
	if p.Comment != "" {
		s += " (" + strings.Join(strings.Fields(p.Comment), " ") + ")"
	}
	return p.Source + ": " + s
}

// ruleProblems returns the ignore and acknowledged rules and the
// --ignore-finding-regex which match none of the findings, which expired,
// or which expire within the given time (0: not reported), in the order of
// the config. A failing check counts as a finding. noData are the enabled
// checks which got no data, with the reason: a rule which matches nothing
// and is only for such checks is unchecked, not unused.
func (ig *ignorer) ruleProblems(findings []checks.Finding, now time.Time, within time.Duration, enabled []string, noData map[string]string) []ruleProblem {
	var problems []ruleProblem
	for _, r := range slices.Concat(ig.config.Ignore, ig.config.Acknowledged) {
		p := ruleProblem{Source: r.Source, Until: r.Until, Comment: r.Comment}
		switch {
		case r.Expired(now):
			p.Problem = "expired"
		case !slices.ContainsFunc(findings, func(f checks.Finding) bool { return r.Match(&f, now) }):
			p.Problem = "unused"
			if !slices.ContainsFunc(enabled, r.ForCheck) {
				p.Reason = "; no check of this run is one it is for (turned off?)"
			}
			if reason := withoutData(r, enabled, noData); reason != "" {
				p.Problem, p.Reason = "unchecked", reason
			}
		case within > 0 && r.Expired(now.Add(within)):
			p.Problem = "expiring"
		default:
			continue
		}
		problems = append(problems, p)
	}
	for _, re := range ig.regexps {
		if !slices.ContainsFunc(findings, func(f checks.Finding) bool { return f.Check != checks.ErrorCheck && regexMatches(re, &f) }) {
			problems = append(problems, ruleProblem{Source: "--ignore-finding-regex " + re.String(), Problem: "unused"})
		}
	}
	return problems
}

// withoutData returns why the enabled checks the rule is for got no data,
// or "" if one of them got data, or the rule is for no enabled check.
func withoutData(r *config.IgnoreRule, enabled []string, noData map[string]string) string {
	var reasons []string
	for _, name := range enabled {
		if !r.ForCheck(name) {
			continue
		}
		reason, ok := noData[name]
		if !ok {
			return ""
		}
		if !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	return strings.Join(reasons, "; ")
}

// checksWithoutData returns the enabled checks which use a data source
// konmon did not get, by name, with the reason.
func checksWithoutData(defs []*checks.Definition, sources map[string]string) map[string]string {
	result := map[string]string{}
	for _, d := range defs {
		for _, u := range d.Uses {
			if reason, ok := sources[u]; ok {
				result[d.Name] = u + ": " + reason
				break
			}
		}
	}
	return result
}

// rules is the number of rules ruleProblems looks at.
func (ig *ignorer) rules() int {
	return len(ig.config.Ignore) + len(ig.config.Acknowledged) + len(ig.regexps)
}

// escalated returns the severity of a finding which is open for openFor
// by the escalate rules, with the after and the source of the rule which
// raised it ("" if none).
func (ig *ignorer) escalated(f *checks.Finding, openFor time.Duration, now time.Time) (string, time.Duration, string) {
	sev, r := ig.config.Escalated(f, openFor, now)
	if r == nil {
		return sev, 0, ""
	}
	return sev, r.AfterDuration(), r.Source
}

// warnExpired logs the rules which do not match any more, each once.
func (ig *ignorer) warnExpired(log *slog.Logger, now time.Time) {
	if ig.warned == nil {
		ig.warned = map[*config.IgnoreRule]bool{}
	}
	for _, r := range ig.config.Expired(now) {
		if ig.warned[r] {
			continue
		}
		ig.warned[r] = true
		log.Warn("ignore rule expired, findings it matched are reported again", "rule", r.Source, "until", r.Until, "comment", r.Comment)
	}
}

var checksFlags checkFlags

var checksCmd = &cobra.Command{
	Use:   "checks",
	Short: "List, test and write checks",
}

var checksListAll bool

var checksListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the enabled checks",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		e, _, err := checksFlags.engine(slog.New(slog.DiscardHandler), nil)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		// Without --all the columns are the same as they always were.
		defs, header := e.Checks(), ""
		if checksListAll {
			defs, header = e.AllChecks(), "\tSTATE"
		}
		_, _ = fmt.Fprintln(w, "NAME\tSEVERITY"+header+"\tMATCH\tREADS\tSOURCE")
		for _, d := range defs {
			match := strings.Join(d.MatchResources, ",")
			if len(d.ExcludeTypes) > 0 {
				match += fmt.Sprintf(" (except %d)", len(d.ExcludeTypes))
			}
			state := ""
			if checksListAll {
				state = "\t" + e.State(d.Name)
			}
			_, _ = fmt.Fprintf(w, "%s\t%s%s\t%s\t%s\t%s\n", d.Name, d.Severity, state, match,
				strings.Join(d.ReadsResources, ","), d.Path)
		}
		return w.Flush()
	},
}

var checksTestCmd = &cobra.Command{
	Use:   "test",
	Short: "Run the *.test.yaml files of the core checks and of --checks directories",
	Long: `Run the test cases next to the checks, without a cluster. Each
NAME.test.yaml holds cases for one check: an object, related objects, the
time and the expected findings. See the files in the checks directory of the
konmon repository. It also fails if a core check has no test file, or a
parameter which no case sets to a value other than its default.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		e, user, err := checksFlags.engine(slog.New(slog.DiscardHandler), nil)
		if err != nil {
			return err
		}
		failed, total := 0, 0
		run := func(files *checks.Files, core bool) {
			for _, p := range files.TestPaths() {
				if !e.Tested(files.Tests[p], core) {
					// The core check is disabled or replaced by a user check.
					continue
				}
				for _, r := range e.RunTests(files.Tests[p]) {
					total++
					if r.Err != nil {
						failed++
						_, _ = fmt.Fprintf(cmd.OutOrStdout(), "FAIL %s: %s\n    %v\n", p, r.Case, r.Err)
					}
				}
			}
		}
		core := checks.CoreFiles()
		run(core, true)
		run(user, false)
		untested := e.Untested(core)
		for _, u := range untested {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "FAIL %s\n", u)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%d of %d test cases passed\n", total-failed, total)
		var errs []string
		if failed > 0 {
			errs = append(errs, fmt.Sprintf("%d test cases failed", failed))
		}
		if len(untested) > 0 {
			errs = append(errs, "the tests of core checks are incomplete")
		}
		if len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
		return nil
	},
}

var checksExplainCmd = &cobra.Command{
	Use:   "explain NAME",
	Short: "Show the documentation of a check",
	Long: `Show what a check reports, why it matters, how to fix it, its parameters
and where it runs: from its doc (NAME.md next to the check). Works for the
core checks and for your own (--checks DIR). The output is Markdown.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		e, _, err := checksFlags.engine(slog.New(slog.DiscardHandler), nil)
		if err != nil {
			return err
		}
		if args[0] == checks.ErrorCheck {
			_, err = io.WriteString(cmd.OutOrStdout(), "check-error is not a check: a finding of this name reports that a check failed (threw) for some objects; its key is the check. Their previous findings stay open meanwhile.\n")
			return err
		}
		all := e.AllChecks()
		i := slices.IndexFunc(all, func(d *checks.Definition) bool { return d.Name == args[0] })
		if i < 0 {
			return fmt.Errorf("no check %q: konmon checks list --all lists them", args[0])
		}
		_, err = io.WriteString(cmd.OutOrStdout(), explain(all[i], e.State(args[0]), buildVersion()))
		return err
	},
}

// explain is the documentation of a check for the terminal: Markdown.
func explain(d *checks.Definition, state, version string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", d.Name)
	if desc := d.Description(); desc != "" {
		b.WriteString(desc + "\n\n")
	}
	fmt.Fprintf(&b, "Severity: %s, %s. Runs on: %s.", d.Severity, state, strings.Join(d.MatchResources, ", "))
	if len(d.ReadsResources) > 0 {
		fmt.Fprintf(&b, " Reads: %s.", strings.Join(d.ReadsResources, ", "))
	}
	fmt.Fprintf(&b, " Source: %s.\n\n", d.Path)
	if d.Doc == nil {
		b.WriteString("The check has no doc: put NAME.md next to it (see docs/checks.md).\n\n")
	} else if d.Doc.Text != "" {
		b.WriteString(d.Doc.Text + "\n\n")
	}
	if len(d.Params) > 0 {
		b.WriteString("## Parameters\n\n")
		if state != "enabled" {
			// Only the checks which run get the values of --check-param.
			b.WriteString("The defaults: the check does not run. ")
		}
		fmt.Fprintf(&b, "--check-param %s.NAME=VALUE\n\n", d.Name)
		for _, name := range slices.Sorted(maps.Keys(d.Params)) {
			v, err := json.Marshal(d.Params[name])
			if err != nil {
				v = []byte(fmt.Sprint(d.Params[name]))
			}
			fmt.Fprintf(&b, "- %s = %s", name, v)
			if d.Doc != nil && d.Doc.Params[name] != "" {
				b.WriteString(": " + d.Doc.Params[name])
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if url := d.PageURL(version); url != "" {
		fmt.Fprintf(&b, "More, with examples: %s\n", url)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

var checksTypesCmd = &cobra.Command{
	Use:   "types",
	Short: "Print konmon.d.ts, the TypeScript types for writing checks",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		_, err := io.WriteString(cmd.OutOrStdout(), core.Types())
		return err
	},
}

func init() {
	checksFlags.register(checksCmd.PersistentFlags())
	checksListCmd.Flags().BoolVar(&checksListAll, "all", false,
		"Also list the checks which are disabled or off by default, with a STATE column.")
	checksCmd.AddCommand(checksListCmd, checksExplainCmd, checksTestCmd, checksTypesCmd)
	rootCmd.AddCommand(checksCmd)
}

// storeTypeWith decides which types are stored: those of the checks
// (Engine.Store), and Secrets (their metadata) with
// --secrets-age-recipient: their stored data belongs to them (pruning keeps
// the data of the Secrets which exist).
func storeTypeWith(e *checks.Engine, secrets bool) func(schema.GroupResource) bool {
	return func(gr schema.GroupResource) bool {
		return e.Store(gr) || (secrets && gr == schema.GroupResource{Resource: "secrets"})
	}
}

// warnUnserved logs core-group resources (names without a dot) which checks
// name in match or reads but the cluster does not serve: usually a missing
// group ("deployments" is the core group; use "deployments.apps"). Names
// with a group are not reported: checks for optional CRDs are normal.
func warnUnserved(e *checks.Engine, disc discovery.DiscoveryInterface, log *slog.Logger) {
	lists, err := discovery.ServerPreferredResources(disc)
	if err != nil {
		// Partial discovery would make served types look missing; the
		// watcher reports discovery errors.
		return
	}
	served := map[schema.GroupResource]struct{}{}
	for _, l := range lists {
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range l.APIResources {
			served[schema.GroupResource{Group: gv.Group, Resource: r.Name}] = struct{}{}
		}
	}
	for _, d := range e.Checks() {
		for _, r := range append(append([]string{}, d.MatchResources...), d.ReadsResources...) {
			gr, err := checks.ParseResource(r)
			if err != nil || gr.Group != "" {
				continue // "*" or a resource with a group
			}
			if _, ok := served[gr]; !ok {
				log.Warn("check names a resource the cluster does not serve", "check", d.Name, "resource", r,
					"hint", "a name without a dot is the core group, e.g. use deployments.apps")
			}
		}
	}
}
