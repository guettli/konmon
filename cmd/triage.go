package cmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/store"
)

var (
	triageOpts          checkOptions
	triageFromDB        bool
	triageBaseline      bool
	triageBaselineUntil string
	triageSnoozeFor     string
	triageReview        bool
)

// defaultConfigFile is the config file triage writes if there is no --config.
const defaultConfigFile = ".konmon.yaml"

var triageCmd = &cobra.Command{
	Use:   "triage [CHECK...]",
	Short: "Walk through the findings and write ignore rules and condition polarity to a config file",
	Long: `Walk through the open findings, grouped by pattern, and decide for each
group with one key: teach konmon the polarity of a condition (t, f, b; T, F, B
for all resource types), ignore findings like it (1-9: the scope, with the
number of findings it hides), snooze them (s), or keep them as a real problem
(k). Rules get a comment like "triage 2026-12-01: ignored": c replaces it
with your own, u undoes the last answer. The answers are written to the config
file (the last --config, or .konmon.yaml without it) after each decision,
keeping its comments. A missing file is created.
The cluster is never changed: review the file and deploy it like any config.

An ignore rule which hides only part of a group (only one object) leaves the
rest open, and triage asks about them next: 'konmon triage orphaned' walks the orphans one
by one, each with its own reason, like 'korphan ignore' (which wrote an
annotation into the cluster instead).

Findings come from listing the cluster once, like 'konmon check' (same flags),
or with --from-db from the database of a running 'konmon run' (--db).

With --review the rules of the config file are walked instead of the
findings: keep, drop, or change the expiry of each, with how many findings
of this run it matches. The ones to look at come first: expired, matching
no finding (the problem may be gone, or come back from time to time), and
expiring within 14 days. A rule only for checks which got no data (without
--use-db, metrics-server, ...) is shown as not known. Only the rules of the
file triage writes (the last --config) are walked. Give the flags of the
deployed konmon: a rule for what this run leaves out matches nothing.

With --baseline nothing is asked: every open finding gets a narrow ignore
rule (this object) which expires after --baseline-until, so the cluster is
quiet now and only new problems are reported. Running it again adds only new
findings. Failing checks and acknowledged findings are never baselined.

Examples:
  konmon triage --context prod
  konmon triage --context prod --config konmon.yaml
  konmon triage --config shared.yaml --config prod.yaml -n 'team-*'
  konmon triage --from-db --db /data/konmon.db --config konmon.yaml
  konmon triage orphaned --context prod --config konmon.yaml
  konmon triage --context prod --config konmon.yaml --baseline
  konmon triage --context prod --config konmon.yaml --review
  konmon triage --context prod --min-severity info   # also best practice`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return triage(cmd.Context(), cmd, args)
	},
}

func init() {
	triageOpts.register(triageCmd.Flags())
	_ = triageCmd.Flags().MarkHidden("output") // interactive: text only
	_ = triageCmd.Flags().MarkHidden("group")  // triage groups on its own
	triageCmd.Flags().Lookup("config").Usage += " Default: " + defaultConfigFile + " in the current directory, created if missing."
	triageCmd.Flags().BoolVar(&triageFromDB, "from-db", false, "Take the open findings from the database of 'konmon run' (--db) instead of listing the cluster.")
	triageCmd.Flags().BoolVar(&triageBaseline, "baseline", false,
		"Do not ask: write one narrow ignore rule per open finding, so only new problems are reported. Like the baseline of a linter.")
	triageCmd.Flags().StringVar(&triageBaselineUntil, "baseline-until", "90d",
		"Expiry of the --baseline rules: YYYY-MM-DD or a number of days (90d), so the findings come back for a real triage. Empty: never.")
	triageCmd.Flags().StringVar(&triageSnoozeFor, "snooze-for", "7d", "How long s snoozes: a number of days (7d) or YYYY-MM-DD.")
	triageCmd.Flags().BoolVar(&triageReview, "review", false,
		"Walk the ignore and acknowledged rules of the config file instead of the findings: keep, drop or change the expiry of each. "+
			"Expired rules, rules which match no finding of this run, rules whose checks got no data and rules which expire within 14 days come first. "+
			"Give the flags of the deployed konmon (--exclude-namespace, --disable-check, ...). Not with --from-db, --baseline, --namespace or check names.")
	rootCmd.AddCommand(triageCmd)
}

func triage(ctx context.Context, cmd *cobra.Command, only []string) error {
	if triageOpts.filter.output != "" && triageOpts.filter.output != "text" {
		return errors.New("triage is interactive: --output is not supported")
	}
	if !triageBaseline && cmd.Flags().Changed("baseline-until") {
		return errors.New("--baseline-until needs --baseline")
	}
	if triageReview {
		if err := validateReview(triageFromDB, triageBaseline, only, triageOpts.filter.namespaces); err != nil {
			return err
		}
	}
	if triageBaseline {
		date, err := parseUntil(triageBaselineUntil, time.Now())
		if err != nil {
			return fmt.Errorf("--baseline-until: %w", err)
		}
		triageBaselineUntil = date
	}
	if _, err := parseUntil(triageSnoozeFor, time.Now()); err != nil || triageSnoozeFor == "" {
		return fmt.Errorf("--snooze-for: %w", cmp.Or(err, errors.New("must not be empty")))
	}
	editor, configs, err := openTriageConfig(cmd.OutOrStdout(), triageOpts.checks.configs)
	if err != nil {
		return err
	}
	triageOpts.checks.configs = configs
	base, err := triageOpts.checks.config()
	if err != nil {
		return err
	}

	// Ctrl-C while listing aborts; at the prompt it ends the program, the
	// answers are already saved.
	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	if triageReview {
		run, err := runChecks(sigCtx, &triageOpts, nil)
		stop()
		if err != nil {
			return err
		}
		l := describeListing(run.listed)
		for _, line := range l.notes(run.uncovered) {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		for _, line := range l.notChecked {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Not checked: "+line)
		}
		t := &triageSession{
			in: bufio.NewReader(cmd.InOrStdin()), out: cmd.OutOrStdout(), editor: editor, base: base,
			now: run.now, ctx: ctx, partial: l.partial() || len(run.uncovered) > 0,
		}
		t.rawKey = rawKeys(cmd.InOrStdin(), t.in)
		enabled := make([]string, 0, len(run.engine.Checks()))
		for _, d := range run.engine.Checks() {
			enabled = append(enabled, d.Name)
		}
		return t.review(run.result.Findings, enabled, checksWithoutData(run.engine.Checks(), run.noData))
	}

	// findings are triaged; universe (not narrowed by -n) is what the
	// counts of the ignore ladder are based on.
	var findings, universe []*checks.Finding
	// hidden: findings --min-severity hides.
	hidden := 0
	// partial: some objects could not be listed, so the counts are too low.
	partial := false
	now := time.Now()
	var st *store.Store
	if triageFromDB || triageOpts.useDB {
		st, err = store.OpenExisting(ctx, dbPath)
		if err != nil {
			stop()
			return err
		}
		defer func() { _ = st.Close() }()
	}
	if triageFromDB {
		if err := triageOpts.validate(); err != nil {
			stop()
			return err
		}
		notBefore, notAfter, err := triageOpts.ageWindow(now)
		if err != nil {
			stop()
			return err
		}
		ignore, err := triageOpts.checks.ignorer()
		if err != nil {
			stop()
			return err
		}
		rows, err := st.FindingsAt(sigCtx, now)
		if err != nil {
			stop()
			return err
		}
		for i := range rows {
			f := &rows[i].Finding
			if len(only) > 0 && !matchGlob(f.Check, only) {
				continue
			}
			if f.Namespace != "" && matchGlob(f.Namespace, triageOpts.checks.excludeNamespaces) {
				continue
			}
			if ignore.ignored(f, now) != "" {
				continue
			}
			universe = append(universe, f)
			if !triageOpts.filter.matchExceptSeverity(f) || !inAgeWindow(f, notBefore, notAfter) {
				continue
			}
			if triageOpts.filter.belowMin(f, only) {
				hidden++
				continue
			}
			findings = append(findings, f)
		}
	} else {
		run, err := runChecks(sigCtx, &triageOpts, only)
		if err != nil {
			stop()
			return err
		}
		findings, now, hidden = run.findings, run.now, run.hidden
		l := describeListing(run.listed)
		partial = l.partial()
		for _, line := range l.notes(run.uncovered) {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		for _, line := range l.notChecked {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Not checked: "+line)
		}
		for i := range run.result.Findings {
			if f := &run.result.Findings[i]; run.ignore.ignored(f, now) == "" {
				universe = append(universe, f)
			}
		}
	}
	stop()

	var hist *historyData
	if st != nil {
		resources := map[string]bool{}
		for _, f := range findings {
			if f.Check == "conditions" {
				resources[findingResource(f)] = true
			}
		}
		if hist, err = loadHistory(ctx, st, resources, now.Add(-triageOpts.historyWindow)); err != nil {
			return err
		}
	}

	t := &triageSession{
		in: bufio.NewReader(cmd.InOrStdin()), out: cmd.OutOrStdout(),
		editor: editor, base: base, all: findings, universe: universe, now: now, store: st, hist: hist, ctx: ctx,
		narrowed: len(only) > 0, partial: partial, hidden: hidden, minSeverity: triageOpts.filter.minSeverity,
		snooze: triageSnoozeFor,
	}
	t.rawKey = rawKeys(cmd.InOrStdin(), t.in)
	if triageBaseline {
		return t.baseline(triageBaselineUntil)
	}
	return t.run()
}

// openTriageConfig opens the config file the answers are written to: the
// last --config, or .konmon.yaml if there is none. A missing file is created
// right away (with its header comment only), so the user knows where the
// answers go even if nothing is answered. It returns the config files to
// read, which now all exist.
func openTriageConfig(out io.Writer, configs []string) (*config.Editor, []string, error) {
	if len(configs) == 0 {
		configs = []string{defaultConfigFile}
	}
	target := configs[len(configs)-1]
	editor, err := config.OpenEditor(target)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		if err := editor.Save(); err != nil {
			return nil, nil, err
		}
		_, _ = fmt.Fprintf(out, "Created %s: the answers are written to it.\n", editor.Path())
	}
	return editor, configs, nil
}

// triageGroup are findings of one pattern: check, resource type, condition,
// status and reason.
type triageGroup struct {
	check, resource, condition, status, reason string
	findings                                   []*checks.Finding
	ev                                         evidence // from the history, if known
}

// severity is the highest severity of the findings of the group (a check
// may report some of them as info).
func (g *triageGroup) severity() string {
	sev := g.findings[0].Severity
	for _, f := range g.findings[1:] {
		if checks.SeverityRank(f.Severity) > checks.SeverityRank(sev) {
			sev = f.Severity
		}
	}
	return sev
}

func (g *triageGroup) title() string {
	s := g.check + "  " + g.resource
	if g.check == checks.ErrorCheck {
		s += g.findings[0].Key // the failing check
	}
	if g.condition != "" {
		s += "  " + g.condition
		if g.status != "" {
			s += "=" + g.status
		}
		if g.reason != "" {
			s += " " + g.reason
		}
	}
	return s
}

// groupFindings groups the findings. hist (may be nil) ranks likely false
// positives first within a severity.
func groupFindings(findings []*checks.Finding, hist *historyData, now time.Time) []*triageGroup {
	byKey := map[string]*triageGroup{}
	var groups []*triageGroup
	for _, f := range findings {
		g := &triageGroup{
			check: f.Check, resource: findingResource(f), condition: f.Condition,
			status: f.Details["status"], reason: f.Details["reason"],
		}
		key := strings.Join([]string{g.check, g.resource, g.condition, g.status, g.reason}, "|")
		if f.Check == checks.ErrorCheck {
			key += "|" + f.Key // one group per failing check
		}
		if old, ok := byKey[key]; ok {
			g = old
		} else {
			byKey[key] = g
			groups = append(groups, g)
		}
		g.findings = append(g.findings, f)
	}
	for _, g := range groups {
		g.ev = assess(hist, g, now)
	}
	slices.SortFunc(groups, func(a, b *triageGroup) int {
		return cmp.Or(
			cmp.Compare(checks.SeverityRank(b.severity()), checks.SeverityRank(a.severity())), // critical first
			cmp.Compare(verdictRank(a.ev.Verdict), verdictRank(b.ev.Verdict)),
			cmp.Compare(len(b.findings), len(a.findings)),
			cmp.Compare(a.title(), b.title()),
		)
	})
	return groups
}

func findingResource(f *checks.Finding) string {
	if f.GVR.Resource == "" {
		return ""
	}
	return checks.FormatResource(f.GVR.GroupResource())
}

func findingObject(f *checks.Finding) string {
	if f.Namespace == "" {
		return f.Name
	}
	return f.Namespace + "/" + f.Name
}

type triageSession struct {
	ctx    context.Context
	in     *bufio.Reader
	out    io.Writer
	editor *config.Editor
	// base is the config of all --config files when the session started,
	// for acknowledged rules of earlier files.
	base *config.Config
	all  []*checks.Finding
	// universe are all findings of the run which are not ignored, also
	// outside -n: the rules are not limited to it.
	universe []*checks.Finding
	// narrowed: only some checks ran, the counts may be too low.
	narrowed bool
	// partial: some objects could not be listed (RBAC), the counts may be
	// too low.
	partial  bool
	now      time.Time
	store    *store.Store    // nil: no history
	reported map[string]bool // resource types for which the report link was shown
	hist     *historyData    // nil: no history
	changes  int
	// rawKey reads one key from the terminal; nil: the answers are lines.
	rawKey func() (byte, error)
	// snooze is the length of a snooze (--snooze-for); "": 7d.
	snooze string
	last   *lastAnswer // nil: nothing to undo
	// original is the config file when the session started: an undo back
	// to it writes it as it was.
	original []byte
	// hidden are the findings --min-severity hid; minSeverity is its value.
	hidden      int
	minSeverity string
}

var errQuit = errors.New("quit")

func (t *triageSession) printf(format string, a ...any) { _, _ = fmt.Fprintf(t.out, format, a...) }

// ask prints the prompt and returns the trimmed answer; io.EOF ends the
// session.
func (t *triageSession) ask(prompt string) (string, error) {
	t.printf("%s", prompt)
	line, err := t.in.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		t.printf("\n")
		return "", errQuit
	}
	return strings.TrimSpace(line), nil
}

func (t *triageSession) run() error {
	groups := groupFindings(t.all, t.hist, t.now)
	if t.hidden > 0 {
		t.printf("%s hidden by --min-severity %s (--min-severity info: also best practice).\n",
			plural(t.hidden, "finding"), cmp.Or(t.minSeverity, checks.SeverityWarning))
	}
	if len(groups) == 0 {
		t.printf("No findings to triage.\n")
		return nil
	}
	if data, err := os.ReadFile(t.editor.Path()); err == nil {
		t.original = data
	}
	t.printf("%s in %s. Answers are saved to %s after each decision.\n", plural(len(t.all), "finding"), plural(len(groups), "group"), t.editor.Path())
	if t.hist == nil {
		t.printf("Tip: with --from-db or --use-db, the condition history ranks likely false positives first.\n")
	}
loop:
	for i := 0; i < len(groups); i++ {
		g := groups[i]
		cfg, err := t.editor.Config()
		if err != nil {
			return err
		}
		open := t.open(g, cfg)
		if len(open) == 0 {
			continue
		}
		// An earlier answer may have hidden some of its findings.
		rest := *g
		rest.findings = open
		err = t.group(i, len(groups), &rest)
		var undo *undoError
		switch {
		case errors.As(err, &undo):
			i = undo.group - 1 // ask about the group of the undone answer again
		case errors.Is(err, errQuit):
			break loop
		case err != nil:
			return err
		}
	}
	if t.changes == 0 {
		t.printf("No changes.\n")
	} else {
		t.printf("Saved %s to %s. Review it (git diff) and deploy it with --config.\n", plural(t.changes, "change"), t.editor.Path())
	}
	return nil
}

// undoError is returned by group after an undo: the group (index) of the undone
// answer is asked about again.
type undoError struct{ group int }

func (u *undoError) Error() string { return "undo" }

// lastAnswer is the answer which u undoes and c comments.
type lastAnswer struct {
	group  int
	what   string // e.g. "Ignored only a/w1 [3/9]"
	before []byte // the content of the config file before it
	// list and rule: the rule it added to the list ignore or acknowledged;
	// "" for a taught polarity, which has no comment.
	list string
	rule config.IgnoreRule
}

// open are the findings of the group which the answers so far do not handle.
func (t *triageSession) open(g *triageGroup, cfg *config.Config) []*checks.Finding {
	var open []*checks.Finding
	for _, f := range g.findings {
		if cfg.Ignored(f, t.now) != nil || cfg.IsAcknowledged(f, t.now) != nil || t.base.IsAcknowledged(f, t.now) != nil {
			continue
		}
		if g.check == "conditions" && g.condition != "" && healthyByPolarity(cfg, g) {
			continue
		}
		open = append(open, f)
	}
	return open
}

// healthyByPolarity reports whether the taught polarity makes every
// condition type of the group healthy with its status, like taught() in
// checks/conditions.ts: the rules of the resource first, then "*".
func healthyByPolarity(cfg *config.Config, g *triageGroup) bool {
	for _, typ := range strings.Split(g.condition, "/") {
		verdict := ""
		for _, key := range []string{g.resource, "*"} {
			r := cfg.Conditions[key]
			if r == nil || verdict != "" {
				continue
			}
			switch {
			case slices.Contains(r.IgnoreTypes, typ):
				verdict = "skip"
			case slices.Contains(r.HealthyWhenTrue, typ):
				verdict = "True"
			case slices.Contains(r.HealthyWhenFalse, typ):
				verdict = "False"
			}
		}
		if verdict != "skip" && verdict != g.status {
			return false
		}
	}
	return true
}

// group asks about one group (index i). An ignore rule which hides only
// part of it ("only this object") leaves the rest open: they are asked about
// again, so a check whose findings are decided one by one (orphaned) can be
// walked object by object.
func (t *triageSession) group(i, total int, g *triageGroup) error {
	for {
		again, err := t.askGroup(i, total, g)
		if err != nil || !again {
			return err
		}
		cfg, err := t.editor.Config()
		if err != nil {
			return err
		}
		open := t.open(g, cfg)
		if len(open) == 0 {
			return nil
		}
		t.printf("  %s of this group left.\n", plural(len(open), "finding"))
		rest := *g
		rest.findings = open
		g = &rest
	}
}

// askGroup asks what to do with the group (index i): one key decides. again
// reports an answer after which the findings it did not hide are asked
// about.
func (t *triageSession) askGroup(i, total int, g *triageGroup) (again bool, err error) {
	namespaces := map[string]bool{}
	var oldest time.Time
	for _, f := range g.findings {
		namespaces[f.Namespace] = true
		if !f.Since.IsZero() && (oldest.IsZero() || f.Since.Before(oldest)) {
			oldest = f.Since
		}
	}
	t.printf("\n[%d/%d] %s   (%s)\n", i+1, total, g.title(), g.severity())
	where := plural(len(g.findings), "finding")
	if len(namespaces) > 1 || !namespaces[""] {
		where += " in " + plural(len(namespaces), "namespace")
	}
	if !oldest.IsZero() {
		where += ", the oldest for " + roundDuration(t.now.Sub(oldest))
	}
	t.printf("      %s\n      e.g. %s: %s\n", where, findingObject(g.findings[0]), g.findings[0].Message)
	canTeach := g.check == "conditions" && g.condition != ""
	if g.ev.Verdict != "" {
		hint := map[string]string{
			verdictFalsePositive: "if that is right for this type, teach the polarity (" + teachKey(g.status) + ")",
			verdictInformational: "if it is not about health, teach it as informational (b)",
			verdictReal:          "keep it (k)",
		}[g.ev.Verdict]
		t.printf("      history: %s: %s. Suggestion: %s.\n", g.ev.Verdict, g.ev.Reason, hint)
	}

	rungs := t.ladder(g)
	menu := func() {
		if canTeach {
			t.printf("  Healthy is   t) True   f) False   b) both (informational)        for %s; T F B: for all resources\n", g.resource)
		}
		t.printf("  Ignore")
		switch {
		case t.narrowed:
			t.printf(" (counts include only the checks of this run)")
		case t.partial:
			t.printf(" (counts may be too low: not everything could be listed)")
		}
		t.printf("\n")
		for i, r := range rungs {
			extra := ""
			if r.count > len(g.findings) {
				extra = fmt.Sprintf("  (+%d more)", r.count-len(g.findings))
			}
			t.printf("  %d) %-60s hides %d%s\n", i+1, r.label, r.count, extra)
		}
		t.printf("  s) snooze %s   k) keep (real problem)   ?) details   n) next   q) quit\n", t.snoozeFor())
		if t.last != nil {
			c := ""
			if t.last.list != "" {
				c = "c) comment or "
			}
			t.printf("  %su) undo the last answer: %s\n", c, t.last.what)
		}
	}
	menu()
	for {
		answer, err := t.key("> ")
		if err != nil {
			return false, err
		}
		switch answer {
		case "t", "f", "b", "T", "F", "B":
			if !canTeach {
				t.printf("  Only conditions findings can be taught.\n")
				continue
			}
			return false, t.teach(i, total, g, answer)
		case "1", "2", "3", "4", "5", "6", "7", "8", "9":
			n, _ := strconv.Atoi(answer)
			if n > len(rungs) {
				t.printf("  There is no %d) here.\n", n)
				continue
			}
			rule := rungs[n-1].rule
			rule.Comment = t.autoComment("ignored")
			return true, t.addRule(i, total, "ignore", &rule, "Ignored "+rungs[n-1].label)
		case "i":
			t.printf("  Press the number of what to ignore, 1-%d.\n", len(rungs))
		case "s":
			rule := groupRule(g)
			rule.Until = t.snoozeUntil()
			rule.Comment = t.autoComment("snoozed")
			return false, t.addRule(i, total, "ignore", &rule, "Snoozed until "+rule.Until)
		case "k":
			rule := groupRule(g)
			rule.Comment = t.autoComment("kept, a real problem")
			return false, t.addRule(i, total, "acknowledged", &rule, "Kept: still reported and alerted, triage does not ask again")
		case "c":
			if err := t.commentLast(); err != nil {
				return false, err
			}
		case "u":
			if t.last == nil {
				t.printf("  Nothing to undo.\n")
				continue
			}
			return false, t.undo()
		case "?":
			t.details(g)
			menu()
		case "n", "":
			return false, nil
		case "q":
			return false, errQuit
		default:
			t.printf("  Unknown answer %s.\n", shown(answer))
		}
	}
}

// teachKey is the key which teaches that status is healthy.
func teachKey(status string) string {
	switch status {
	case "True":
		return "t"
	case "False":
		return "f"
	}
	return "t or f"
}

// autoComment is the comment of a rule written by triage; c replaces it.
func (t *triageSession) autoComment(what string) string {
	return "triage " + t.now.UTC().Format(time.DateOnly) + ": " + what
}

// snoozeFor is the length of a snooze, as typed: 7d, or until a date.
func (t *triageSession) snoozeFor() string {
	s := cmp.Or(t.snooze, "7d")
	if strings.Contains(s, "-") {
		return "until " + s
	}
	return s
}

func (t *triageSession) snoozeUntil() string {
	until, err := parseUntil(cmp.Or(t.snooze, "7d"), t.now)
	if err != nil { // validated before
		until, _ = parseUntil("7d", t.now)
	}
	return until
}

// remember keeps the content of the config file, for undo.
func (t *triageSession) remember(group, total int, what string) (*lastAnswer, error) {
	before, err := t.editor.Bytes()
	if err != nil {
		return nil, err
	}
	return &lastAnswer{group: group, before: before, what: fmt.Sprintf("%s [%d/%d]", what, group+1, total)}, nil
}

// addRule adds a rule to list (ignore or acknowledged) and saves.
func (t *triageSession) addRule(group, total int, list string, rule *config.IgnoreRule, done string) error {
	last, err := t.remember(group, total, done)
	if err != nil {
		return err
	}
	if err := t.add(list, rule); err != nil {
		return err
	}
	if err := t.save(); err != nil {
		return err
	}
	last.list, last.rule = list, *rule
	t.last = last
	t.printf("  %s. c) comment  u) undo\n", strings.SplitN(done, ":", 2)[0])
	return nil
}

func (t *triageSession) add(list string, rule *config.IgnoreRule) error {
	if list == "acknowledged" {
		return t.editor.AddAcknowledged(rule)
	}
	return t.editor.AddIgnore(rule)
}

// commentLast replaces the comment of the rule of the last answer.
func (t *triageSession) commentLast() error {
	if t.last == nil || t.last.list == "" {
		t.printf("  No rule to comment: c comments the ignore, snooze or keep just written.\n")
		return nil
	}
	comment, err := t.ask("  Comment (e.g. why it is fine, a ticket; empty: keep " + strconv.Quote(t.last.rule.Comment) + "): ")
	if err != nil || comment == "" {
		return err
	}
	rule := t.last.rule
	rule.Comment = comment
	if err := t.editor.Restore(t.last.before); err != nil {
		return err
	}
	if err := t.add(t.last.list, &rule); err != nil {
		return err
	}
	if err := t.editor.Save(); err != nil { // the same change: not counted again
		return err
	}
	t.last.rule = rule
	t.printf("  Comment saved.\n")
	return nil
}

// undo restores the config file from before the last answer.
func (t *triageSession) undo() error {
	last := t.last
	t.last = nil
	t.changes--
	if t.changes == 0 && t.original != nil {
		// Back at the start: the file exactly as it was, not formatted.
		if err := t.editor.Revert(t.original); err != nil {
			return err
		}
	} else {
		if err := t.editor.Restore(last.before); err != nil {
			return err
		}
		if err := t.editor.Save(); err != nil {
			return err
		}
	}
	t.printf("  Undone.\n")
	return &undoError{group: last.group}
}

// teach teaches the polarity of the condition of the group: key t, f or b
// for its resource type, T, F or B for all.
func (t *triageSession) teach(i, total int, g *triageGroup, key string) error {
	types := strings.Split(g.condition, "/")
	list := map[string]string{"t": config.HealthyWhenTrue, "f": config.HealthyWhenFalse, "b": config.IgnoreTypes}[strings.ToLower(key)]
	resource, scope := g.resource, ""
	if key != strings.ToLower(key) {
		resource, scope = "*", " (for ALL resources)"
	}
	last, err := t.remember(i, total, "Taught "+strings.Join(types, ", ")+" "+list+scope)
	if err != nil {
		return err
	}
	resource, err = t.editor.Teach(resource, list, types)
	if err != nil {
		return err
	}
	if err := t.save(); err != nil {
		return err
	}
	t.last = last
	t.printf("  Added to conditions.%s.%s: %s%s. u) undo\n", resource, list, strings.Join(types, ", "), scope)
	if (list == config.HealthyWhenTrue && g.status == "False") || (list == config.HealthyWhenFalse && g.status == "True") {
		t.printf("  Note: the current status %s is unhealthy by this rule, these findings stay.\n", g.status)
	}
	if _, group, _ := strings.Cut(g.resource, "."); !builtinGroups[group] && !t.reported[g.resource] {
		// Not a Kubernetes API: if the project is public, everybody should
		// get the rule. Once per resource type.
		if t.reported == nil {
			t.reported = map[string]bool{}
		}
		t.reported[g.resource] = true
		rule := fmt.Sprintf("conditions:\n  %s:\n    %s: [%s]\n", resource, list, strings.Join(types, ", "))
		t.printf("  If %s comes from a public project, please tell the maintainers of konmon, so everybody\n"+
			"  gets this rule (nothing is sent, you edit it before you submit):\n  %s\n",
			g.resource, falsePositiveURL(g.check, g.resource, g.condition, g.status, g.reason, rule))
	}
	return nil
}

// rung is one scope of the ignore ladder.
type rung struct {
	label string
	rule  config.IgnoreRule
	count int // current findings it hides
}

// groupRule matches the findings of the group everywhere.
func groupRule(g *triageGroup) config.IgnoreRule {
	r := config.IgnoreRule{Check: config.GlobQuote(g.check), Resource: config.GlobQuote(g.resource), Condition: config.GlobQuote(g.condition)}
	if g.check == checks.ErrorCheck {
		// Only the failures of this check, never every failing check.
		r.Key = config.GlobQuote(g.findings[0].Key)
	}
	if g.check == "conditions" && g.condition != "" {
		// The message of the conditions check starts with this.
		r.Message = config.ConditionMessage(g.condition, g.status, g.reason)
	}
	return r
}

func (t *triageSession) ladder(g *triageGroup) []rung {
	f := g.findings[0]
	group := groupRule(g)
	// The answers so far: what they already hide is not counted again.
	cfg, _ := t.editor.Config()
	var rungs []rung
	add := func(label string, r config.IgnoreRule) {
		r.Comment = "-" // counted before the comment is asked
		if r.Compile() != nil {
			return
		}
		for _, old := range rungs {
			if sameRule(&old.rule, &r) {
				return
			}
		}
		count := 0
		for _, other := range t.universe {
			if cfg != nil && cfg.Ignored(other, t.now) != nil {
				continue
			}
			if r.Match(other, t.now) {
				count++
			}
		}
		rungs = append(rungs, rung{label: label, rule: r, count: count})
	}
	if f.Check == checks.ErrorCheck {
		// Never offer to hide every failing check with one key.
		add("only failures of check "+f.Key, config.IgnoreRule{Check: f.Check, Key: config.GlobQuote(f.Key)})
		return rungs
	}
	add("only "+findingObject(f), config.IgnoreRule{
		Check: config.GlobQuote(f.Check), Resource: config.GlobQuote(g.resource), Namespace: config.GlobQuote(f.Namespace),
		Name: config.GlobQuote(f.Name), Key: config.GlobQuote(f.Key), Condition: config.GlobQuote(f.Condition), Container: config.GlobQuote(f.Container),
	})
	if f.Namespace != "" {
		r := group
		r.Namespace = config.GlobQuote(f.Namespace)
		add("these findings in namespace "+f.Namespace, r)
	}
	add("these findings everywhere", group)
	if g.condition != "" {
		add(fmt.Sprintf("condition %s of %s, any status and reason", g.condition, g.resource), config.IgnoreRule{Check: g.check, Resource: g.resource, Condition: g.condition})
	}
	if g.resource != "" {
		add(fmt.Sprintf("every %s finding of %s", g.check, g.resource), config.IgnoreRule{Check: g.check, Resource: g.resource})
	}
	add("every finding of check "+g.check, config.IgnoreRule{Check: g.check})
	return rungs
}

func sameRule(a, b *config.IgnoreRule) bool {
	return a.Check == b.Check && a.Resource == b.Resource && a.Namespace == b.Namespace && a.Name == b.Name &&
		a.Condition == b.Condition && a.Container == b.Container && a.Key == b.Key && a.Message == b.Message
}

func (t *triageSession) details(g *triageGroup) {
	for i, f := range g.findings {
		if i == 10 {
			t.printf("  … and %d more\n", len(g.findings)-10)
			break
		}
		t.printf("  %s\n", levelLine(f, f.Line(t.now)))
	}
	if t.store == nil {
		t.printf("  (condition history: run with --from-db or --use-db)\n")
		return
	}
	f := g.findings[0]
	objs, err := t.store.FindObjects(t.ctx, f.GVR.Resource, f.GVR.Group, f.Namespace, f.Name)
	if err != nil || len(objs) == 0 {
		return
	}
	t.printf("  History of %s, last 7 days:\n", findingObject(f))
	_ = printHistory(t.ctx, t.out, t.store, &objs[len(objs)-1], t.now.Add(-7*24*time.Hour))
}

func (t *triageSession) save() error {
	if err := t.editor.Save(); err != nil {
		return err
	}
	t.changes++
	return nil
}

// baseline writes one narrow ignore rule per finding, without asking.
func (t *triageSession) baseline(until string) error {
	until, err := parseUntil(until, t.now)
	if err != nil {
		return fmt.Errorf("--baseline-until: %w", err)
	}
	comment := "baseline " + t.now.UTC().Format(time.DateOnly)
	added, skipped := 0, 0
	for _, f := range t.all {
		if f.Check == checks.ErrorCheck || t.base.IsAcknowledged(f, t.now) != nil {
			skipped++
			continue
		}
		rule := &config.IgnoreRule{
			Check: config.GlobQuote(f.Check), Resource: config.GlobQuote(findingResource(f)), Namespace: config.GlobQuote(f.Namespace),
			Name: config.GlobQuote(f.Name), Key: config.GlobQuote(f.Key), Condition: config.GlobQuote(f.Condition), Container: config.GlobQuote(f.Container),
			Until: until, Comment: comment,
		}
		if err := t.editor.AddIgnore(rule); err != nil {
			return fmt.Errorf("%s: %w", f.Line(t.now), err)
		}
		added++
	}
	if added > 0 {
		if err := t.save(); err != nil {
			return err
		}
	}
	switch {
	case added == 0:
		t.printf("Baseline: no new findings.\n")
	case until != "":
		t.printf("Baseline: added %s to %s, expiring after %s.\n", plural(added, "ignore rule"), t.editor.Path(), until)
	default:
		t.printf("Baseline: added %s to %s.\n", plural(added, "ignore rule"), t.editor.Path())
	}
	if skipped > 0 {
		t.printf("Not baselined: %s (failing checks or acknowledged).\n", plural(skipped, "finding"))
	}
	return nil
}

// parseUntil accepts "", YYYY-MM-DD (today or later) or a number of days
// ("30d") and returns the date.
func parseUntil(s string, now time.Time) (string, error) {
	if s == "" {
		return "", nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return now.UTC().AddDate(0, 0, n).Format(time.DateOnly), nil
		}
	}
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return "", errors.New("want YYYY-MM-DD or a number of days like 30d")
	}
	if d.Before(now.UTC().Truncate(24 * time.Hour)) {
		return "", errors.New("that day is in the past")
	}
	return s, nil
}

// builtinGroups are the API groups of Kubernetes itself: their conditions
// are not reported upstream by triage ("" is the core group).
var builtinGroups = map[string]bool{
	"": true, "apps": true, "batch": true, "autoscaling": true, "policy": true,
	"admissionregistration.k8s.io": true, "apiextensions.k8s.io": true, "apiregistration.k8s.io": true,
	"authentication.k8s.io": true, "authorization.k8s.io": true, "certificates.k8s.io": true,
	"coordination.k8s.io": true, "discovery.k8s.io": true, "events.k8s.io": true,
	"flowcontrol.apiserver.k8s.io": true, "internal.apiserver.k8s.io": true, "networking.k8s.io": true,
	"node.k8s.io": true, "rbac.authorization.k8s.io": true, "resource.k8s.io": true,
	"scheduling.k8s.io": true, "storage.k8s.io": true, "storagemigration.k8s.io": true,
}
