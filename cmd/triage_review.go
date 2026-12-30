package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
)

// reviewExpiringWithin: triage --review shows rules which expire within
// this time first, like check --unused-rules by default.
const reviewExpiringWithin = 14 * 24 * time.Hour

// reviewRule is a rule of the config file, with what it hides in this run.
type reviewRule struct {
	ref   config.RuleRef
	hides []*checks.Finding
	// problem is "" (it hides findings, no expiry soon), or as in
	// ruleProblem: expired, unused, unchecked or expiring.
	problem, reason string
}

// reviewRank orders the rules: the ones to look at first.
func reviewRank(problem string) int {
	switch problem {
	case "expired":
		return 0
	case "unused":
		return 1
	case "unchecked":
		return 2
	case "expiring":
		return 3
	}
	return 4
}

// reviewRules returns the ignore and acknowledged rules of the config file
// the editor writes, with the findings of the run they match, the ones to
// look at first. noData: as for ruleProblems.
func (t *triageSession) reviewRules(findings []checks.Finding, enabled []string, noData map[string]string) ([]*reviewRule, error) {
	refs, err := t.editor.Rules()
	if err != nil {
		return nil, err
	}
	rules := make([]*reviewRule, 0, len(refs))
	for _, ref := range refs {
		r := &reviewRule{ref: ref}
		for i := range findings {
			if ref.Rule.Match(&findings[i], t.now) {
				r.hides = append(r.hides, &findings[i])
			}
		}
		switch {
		case ref.Rule.Expired(t.now):
			r.problem = "expired"
		case len(r.hides) == 0:
			r.problem = "unused"
			if !slices.ContainsFunc(enabled, ref.Rule.ForCheck) {
				r.reason = "; no check of this run is one it is for (turned off?)"
			}
			if reason := withoutData(ref.Rule, enabled, noData); reason != "" {
				r.problem, r.reason = "unchecked", reason
			}
		case ref.Rule.Expired(t.now.Add(reviewExpiringWithin)):
			r.problem = "expiring"
		}
		rules = append(rules, r)
	}
	slices.SortStableFunc(rules, func(a, b *reviewRule) int { return cmp.Compare(reviewRank(a.problem), reviewRank(b.problem)) })
	return rules, nil
}

// review walks the rules of the config file: keep, drop, or change the
// expiry of each.
func (t *triageSession) review(findings []checks.Finding, enabled []string, noData map[string]string) error {
	rules, err := t.reviewRules(findings, enabled, noData)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		t.printf("No ignore or acknowledged rules in %s.\n", t.editor.Path())
		return nil
	}
	problems := 0
	for _, r := range rules {
		if r.problem != "" {
			problems++
		}
	}
	t.printf("%s in %s, %d to look at first. Answers are saved after each decision.\n", plural(len(rules), "rule"), t.editor.Path(), problems)
	if t.partial {
		t.printf("Not everything could be listed: a rule for what is missing matches nothing here.\n")
	}
loop:
	for i, r := range rules {
		err := t.reviewOne(i, len(rules), r)
		switch {
		case errors.Is(err, errQuit):
			break loop
		case err != nil:
			return err
		}
	}
	if t.changes == 0 {
		t.printf("No changes.\n")
	} else {
		t.printf("Saved %s to %s. Review it (git diff) and deploy it with --config. The findings of a dropped rule are reported again.\n",
			plural(t.changes, "change"), t.editor.Path())
	}
	return nil
}

// state says what the rule does in this run.
func (r *reviewRule) state() string {
	switch r.problem {
	case "expired":
		return "expired, it matched until " + r.ref.Rule.Until
	case "unused":
		return "matches no finding of this run: the problem may be gone, or it comes back from time to time" + r.reason
	case "unchecked":
		return "not known, its checks got no data: " + r.reason
	}
	s := "matches " + plural(len(r.hides), "finding")
	if r.ref.List == "acknowledged" {
		s += " (still reported)"
	}
	if r.problem == "expiring" {
		s += ", expires soon: it matches until " + r.ref.Rule.Until
	}
	return s
}

// ruleText is the fields of a rule which are set, like in the file.
func ruleText(r *config.IgnoreRule) string {
	var parts []string
	for _, f := range []struct{ name, value string }{
		{"check", r.Check},
		{"resource", r.Resource},
		{"namespace", r.Namespace},
		{"name", r.Name},
		{"condition", r.Condition},
		{"container", r.Container},
		{"key", r.Key},
		{"message", r.Message},
		{"until", r.Until},
	} {
		if f.value != "" {
			parts = append(parts, f.name+": "+f.value)
		}
	}
	return strings.Join(parts, "  ")
}

// reviewOne asks about one rule.
func (t *triageSession) reviewOne(i, total int, r *reviewRule) error {
	rule := r.ref.Rule
	t.printf("\n[%d/%d] %s\n      %s\n      %s\n      comment: %s\n", i+1, total, t.editor.Source(r.ref), ruleText(rule), r.state(),
		strings.Join(strings.Fields(rule.Comment), " "))
	menu := func() {
		t.printf("  k) keep, next   d) drop   e) change the expiry   ?) what it matches   q) quit\n")
	}
	menu()
	for {
		answer, err := t.key("> ")
		if err != nil {
			return err
		}
		switch answer {
		case "k", "n", "":
			return nil
		case "d":
			if err := t.editor.RemoveRule(r.ref); err != nil {
				t.printf("  %v.\n", err) // e.g. an alias of a rule: edit the file
				continue
			}
			if err := t.save(); err != nil {
				return err
			}
			t.printf("  Dropped.\n")
			return nil
		case "e":
			done, err := t.changeUntil(r)
			if err != nil || done {
				return err
			}
		case "?":
			t.matches(r)
			menu()
		case "q":
			return errQuit
		default:
			t.printf("  Unknown answer %s.\n", shown(answer))
		}
	}
}

// changeUntil asks for the new last day of the rule. done is false if the
// answer was empty or wrong: then the rule is asked about again.
func (t *triageSession) changeUntil(r *reviewRule) (done bool, err error) {
	answer, err := t.ask("  Until (YYYY-MM-DD or a number of days like 30d; never: no expiry; empty: back): ")
	if err != nil || answer == "" {
		return false, err
	}
	until := ""
	if answer != "never" {
		if until, err = parseUntil(answer, t.now); err != nil {
			t.printf("  %v.\n", err)
			return false, nil
		}
	}
	if until == r.ref.Rule.Until {
		t.printf("  Unchanged.\n")
		return true, nil
	}
	if err := t.editor.SetUntil(r.ref, until); err != nil {
		t.printf("  %v.\n", err)
		return false, nil
	}
	if err := t.save(); err != nil {
		return false, err
	}
	if until == "" {
		t.printf("  It never expires now.\n")
	} else {
		t.printf("  It matches until %s now.\n", until)
	}
	return true, nil
}

// matches prints the findings the rule matches in this run.
func (t *triageSession) matches(r *reviewRule) {
	if len(r.hides) == 0 {
		t.printf("  It matches no finding of this run.\n")
		return
	}
	for i, f := range r.hides {
		if i == 10 {
			t.printf("  … and %d more\n", len(r.hides)-10)
			break
		}
		t.printf("  %s\n", levelLine(f, f.Line(t.now)))
	}
}

// validateReview checks the flags of triage --review: the rules are
// matched against the findings of one run over everything.
func validateReview(fromDB, baseline bool, only, namespaces []string) error {
	for _, c := range []struct {
		set  bool
		flag string
	}{
		{fromDB, "--from-db (the database does not store the findings a rule hides)"},
		{baseline, "--baseline"},
		{len(only) > 0, "check names"},
		{len(namespaces) > 0, "--namespace"},
	} {
		if c.set {
			return fmt.Errorf("--review matches the rules against a run of all checks in all namespaces: not with %s", c.flag)
		}
	}
	return nil
}
