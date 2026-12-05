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
}

func (o *findingFilter) register(f *pflag.FlagSet) {
	f.StringSliceVarP(&o.namespaces, "namespace", "n", nil,
		"Only show findings of objects in these namespaces (cluster-scoped objects are left out; failing checks are always shown). Comma-separated, glob patterns allowed.")
	f.StringVar(&o.minSeverity, "min-severity", checks.SeverityWarning,
		"Only show findings of this severity or higher: critical, warning or info (best practice, never alerts). Findings of a check named as an argument and failing checks are always shown.")
	f.StringVarP(&o.output, "output", "o", "text", "Output format: text, wide (text with resource.group, as in ignore rules) or json.")
}

func (o *findingFilter) validate() error {
	if checks.SeverityRank(cmp.Or(o.minSeverity, checks.SeverityWarning)) == 0 {
		return fmt.Errorf("--min-severity %q: want critical, warning or info", o.minSeverity)
	}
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

// belowMin reports whether --min-severity hides a finding.
func (o *findingFilter) belowMin(f *checks.Finding, only []string) bool {
	if f.Check == checks.ErrorCheck || slices.Contains(only, f.Check) {
		return false
	}
	return checks.SeverityRank(f.Severity) < checks.SeverityRank(cmp.Or(o.minSeverity, checks.SeverityWarning))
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
type shownFinding struct {
	finding *checks.Finding
	line    string
}

// printFindingLines prints the findings which alert (warning, critical)
// first, then info findings below a header, each group sorted.
func printFindingLines(w io.Writer, shown []shownFinding) (alerting, info int) {
	var alertingLines, infoLines []string
	for _, s := range shown {
		if checks.Alerts(s.finding.Severity) {
			alertingLines = append(alertingLines, s.line)
		} else {
			infoLines = append(infoLines, s.line)
		}
	}
	slices.Sort(alertingLines)
	slices.Sort(infoLines)
	for _, l := range alertingLines {
		_, _ = fmt.Fprintln(w, l)
	}
	if len(infoLines) > 0 {
		_, _ = fmt.Fprintln(w, "Info (best practice, never alerts):")
		for _, l := range infoLines {
			_, _ = fmt.Fprintln(w, l)
		}
	}
	return len(alertingLines), len(infoLines)
}

// countText is "2 findings, 1 info finding, 5 hidden by --min-severity
// warning": info only if there is some, hidden only if any.
func (o *findingFilter) countText(alerting, info, hidden int) string {
	parts := []string{plural(alerting, "finding")}
	if info > 0 {
		parts = append(parts, plural(info, "info finding"))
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
	Since     time.Time         `json:"since,omitzero"`
	FirstSeen time.Time         `json:"firstSeen,omitzero"`
}

func toJSONFinding(f *checks.Finding) jsonFinding {
	j := jsonFinding{
		Check: f.Check, Severity: f.Severity,
		Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, UID: f.UID, Key: f.Key,
		Message: f.Message, Condition: f.Condition, Container: f.Container, Details: f.Details,
		Since: f.Since,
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
