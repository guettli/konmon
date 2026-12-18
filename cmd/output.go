package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/guettli/konmon/internal/checks"
)

// findingFilter selects the findings `check` and `findings` print.
type findingFilter struct {
	namespaces  []string
	minSeverity string
	output      string
	group       bool
}

func (o *findingFilter) register(f *pflag.FlagSet) {
	f.StringSliceVarP(&o.namespaces, "namespace", "n", nil,
		"Only show findings of objects in these namespaces (cluster-scoped objects are left out; failing checks are always shown). Comma-separated, glob patterns allowed.")
	f.StringVar(&o.minSeverity, "min-severity", checks.SeverityWarning,
		"Only show findings of this severity or higher: crit (critical), warn (warning) or info (best practice, never alerts). Findings of a check named as an argument and failing checks are always shown.")
	f.StringVarP(&o.output, "output", "o", "text", "Output format: text, wide (text with resource.group, as in ignore rules) or json.")
	f.BoolVar(&o.group, "group", true,
		"Show findings which a check groups (e.g. the objects of one Helm release) as one line; --group=false shows each. -o wide and -o json are never grouped.")
}

func (o *findingFilter) validate() error {
	sev := checks.ParseSeverity(cmp.Or(o.minSeverity, checks.SeverityWarning))
	if sev == "" {
		return fmt.Errorf("--min-severity %q: want crit, warn or info", o.minSeverity)
	}
	o.minSeverity = sev
	for _, p := range o.namespaces {
		if _, err := path.Match(p, ""); err != nil {
			return fmt.Errorf("--namespace: invalid pattern %q: %w", p, err)
		}
	}
	if o.output != "text" && o.output != "wide" && o.output != "json" {
		return fmt.Errorf("--output %q: want text, wide or json", o.output)
	}
	return nil
}

// grouped reports whether the text output groups findings: not with -o
// wide, which is for writing ignore rules, one per object.
func (o *findingFilter) grouped() bool {
	return o.group && o.output != "wide"
}

// line is the text line of a finding: with resource.group for -o wide.
func (o *findingFilter) line(f *checks.Finding, now time.Time) string {
	if o.output == "wide" {
		return f.WideLine(now)
	}
	return f.Line(now)
}

// plainNamespaces returns the --namespace values if none is a glob
// pattern: a namespace user may list objects in them, but not in all
// namespaces.
func (o *findingFilter) plainNamespaces() []string {
	return plainNamespaces(o.namespaces)
}

// plainNamespaces returns patterns without duplicates if none is a glob
// pattern; nil otherwise.
func plainNamespaces(patterns []string) []string {
	if slices.ContainsFunc(patterns, func(p string) bool { return strings.ContainsAny(p, `*?[\`) }) {
		return nil
	}
	var namespaces []string
	for _, ns := range patterns {
		if !slices.Contains(namespaces, ns) {
			namespaces = append(namespaces, ns)
		}
	}
	return namespaces
}

// match reports whether a finding is shown. only are the checks named as
// arguments: their findings are shown whatever their severity ('konmon
// check orphaned' shows orphans, which are info).
func (o *findingFilter) match(f *checks.Finding, only []string) bool {
	return o.matchExceptSeverity(f) && !o.belowMin(f, only)
}

// belowMin reports whether --min-severity hides a finding. A guessed
// condition (info) counts as warning: it is shown by default, so that its
// polarity can be taught.
func (o *findingFilter) belowMin(f *checks.Finding, only []string) bool {
	if f.Check == checks.ErrorCheck || slices.Contains(only, f.Check) {
		return false
	}
	sev := f.Severity
	if f.Guessed() {
		sev = checks.SeverityWarning
	}
	return checks.SeverityRank(sev) < checks.SeverityRank(checks.ParseSeverity(cmp.Or(o.minSeverity, checks.SeverityWarning)))
}

func (o *findingFilter) matchExceptSeverity(f *checks.Finding) bool {
	if f.Check == checks.ErrorCheck {
		// A failing check makes every result incomplete, whatever the
		// filter: never hide it.
		return true
	}
	if len(o.namespaces) > 0 {
		if f.Namespace == "" || !matchGlob(f.Namespace, o.namespaces) {
			return false
		}
	}
	return true
}

// shownFinding is a finding with its text line, for printFindingLines.
// firstSeen is set by `findings`.
type shownFinding struct {
	finding   *checks.Finding
	line      string
	firstSeen time.Time
}

// groupLines replaces two or more findings of one check with the same
// Group and severity by one line: "  group (n objects) (age) [check]", the
// age from the oldest since, "  [since t]" from
// the oldest firstSeen. The counts are of the findings.
func groupLines(shown []shownFinding, now time.Time) (lines []shownFinding, counts []int) {
	type key struct{ check, group, severity, level string }
	byKey := map[key][]shownFinding{}
	for _, s := range shown {
		if f := s.finding; f.Group != "" {
			k := key{f.Check, f.Group, f.Severity, f.Level()}
			byKey[k] = append(byKey[k], s)
		}
	}
	done := map[key]bool{}
	for _, s := range shown {
		f := s.finding
		k := key{f.Check, f.Group, f.Severity, f.Level()}
		members := byKey[k]
		if f.Group == "" || len(members) < 2 {
			lines, counts = append(lines, s), append(counts, 1)
			continue
		}
		if done[k] {
			continue
		}
		done[k] = true
		var since, firstSeen time.Time
		for _, m := range members {
			if t := m.finding.Since; !t.IsZero() && (since.IsZero() || t.Before(since)) {
				since = t
			}
			if t := m.firstSeen; !t.IsZero() && (firstSeen.IsZero() || t.Before(firstSeen)) {
				firstSeen = t
			}
		}
		line := fmt.Sprintf("  %s (%d objects)", f.Group, len(members))
		if !since.IsZero() {
			line += fmt.Sprintf(" (%s)", now.Sub(since).Round(time.Second))
		}
		line += fmt.Sprintf(" [%s]", f.Check)
		if !firstSeen.IsZero() {
			line += fmt.Sprintf("  [since %s]", formatTime(firstSeen))
		}
		lines, counts = append(lines, shownFinding{finding: f, line: line}), append(counts, len(members))
	}
	return lines, counts
}

// lineCounts are numbers of findings shown: alerting (warning, critical),
// info, and of those guessed conditions.
type lineCounts struct{ alerting, info, guessed int }

// printFindingLines prints one line per finding, each with its level
// (levelLine): INFO first, then GUESS, UNKNOWN, WARN and CRIT, so the
// most severe are last, next to the prompt; sorted within a level. With
// group, findings of one Group are one line (groupLines). It returns the
// numbers of findings, not lines.
func printFindingLines(w io.Writer, shown []shownFinding, group bool, now time.Time) (c lineCounts) {
	counts := make([]int, len(shown))
	for i := range counts {
		counts[i] = 1
	}
	grouped := false
	if group {
		shown, counts = groupLines(shown, now)
		grouped = slices.ContainsFunc(counts, func(n int) bool { return n > 1 })
	}
	type row struct {
		rank int
		line string
	}
	rows := make([]row, 0, len(shown))
	for i, s := range shown {
		switch {
		case checks.Alerts(s.finding.Severity):
			c.alerting += counts[i]
		case s.finding.Guessed():
			c.guessed += counts[i]
		default:
			c.info += counts[i]
		}
		rows = append(rows, row{levelRank(s.finding), levelLine(s.finding, s.line)})
	}
	slices.SortFunc(rows, func(a, b row) int { return cmp.Or(cmp.Compare(a.rank, b.rank), strings.Compare(a.line, b.line)) })
	for _, r := range rows {
		_, _ = fmt.Fprintln(w, r.line)
	}
	if grouped {
		_, _ = fmt.Fprintln(w, "Lines with \"(n objects)\" stand for several findings: --group=false lists each.")
	}
	return c
}

// levelLine is the line of a finding with its level in front:
// "WARN    ns pods name message [check]".
func levelLine(f *checks.Finding, line string) string {
	return fmt.Sprintf("%-7s %s", f.Level(), strings.TrimLeft(line, " "))
}

// levelRank orders the lines: by severity, an unknown condition before the
// known ones of its severity, a guessed one after info.
func levelRank(f *checks.Finding) int {
	r := 4 * checks.SeverityRank(f.Severity)
	switch f.Level() {
	case "UNKNOWN":
		r -= 2
	case "GUESS":
		r++
	}
	return r
}

// countText is "2 findings, 1 info finding, 5 hidden by --min-severity
// warning": info only if there is some, hidden only if any.
func (o *findingFilter) countText(c lineCounts, hidden int) string {
	parts := []string{plural(c.alerting, "finding")}
	if c.guessed > 0 {
		parts = append(parts, plural(c.guessed, "guessed condition"))
	}
	if c.info > 0 {
		parts = append(parts, plural(c.info, "info finding"))
	}
	if hidden > 0 {
		parts = append(parts, fmt.Sprintf("%d hidden by --min-severity %s", hidden, cmp.Or(o.minSeverity, checks.SeverityWarning)))
	}
	return strings.Join(parts, ", ")
}

// ignoredText is ", 3 ignored" or "".
func ignoredText(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d ignored", n)
}

// plural is "1 check" or "2 checks".
func plural(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// jsonFinding is a finding in the output of -o json.
type jsonFinding struct {
	Check     string            `json:"check"`
	Severity  string            `json:"severity"`
	Resource  string            `json:"resource,omitempty"` // resource.group, as in --exclude-resource
	Kind      string            `json:"kind,omitempty"`
	Namespace string            `json:"namespace,omitempty"`
	Name      string            `json:"name,omitempty"`
	UID       string            `json:"uid,omitempty"`
	Key       string            `json:"key,omitempty"`
	Message   string            `json:"message"`
	Condition string            `json:"condition,omitempty"`
	Container string            `json:"container,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	Group     string            `json:"group,omitempty"`
	Since     time.Time         `json:"since,omitzero"`
	FirstSeen time.Time         `json:"firstSeen,omitzero"`
}

func toJSONFinding(f *checks.Finding) jsonFinding {
	j := jsonFinding{
		Check: f.Check, Severity: f.Severity,
		Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, UID: f.UID, Key: f.Key,
		Message: f.Message, Condition: f.Condition, Container: f.Container, Details: f.Details,
		Group: f.Group, Since: f.Since,
	}
	if f.GVR.Resource != "" {
		j.Resource = checks.FormatResource(f.GVR.GroupResource())
	}
	return j
}

// sortJSONFindings orders like the text output: the findings which alert
// first, then by namespace, resource, name and check.
func sortJSONFindings(fs []jsonFinding) {
	slices.SortFunc(fs, func(a, b jsonFinding) int {
		ka := []string{alertRank(a.Severity), a.Namespace, a.Resource, a.Name, a.Check, a.Key}
		kb := []string{alertRank(b.Severity), b.Namespace, b.Resource, b.Name, b.Check, b.Key}
		return slices.Compare(ka, kb)
	})
}

// alertRank sorts the findings which alert before info.
func alertRank(severity string) string {
	if checks.Alerts(severity) {
		return "0"
	}
	return "1"
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// joinSorted sorts and joins names for messages.
func joinSorted(names []string) string {
	slices.Sort(names)
	return strings.Join(names, ", ")
}
