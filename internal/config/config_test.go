package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
)

var now = time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)

func widget(namespace, condition, message string) *checks.Finding {
	return &checks.Finding{
		Check:     "conditions",
		GVR:       schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"},
		Namespace: namespace, Name: "w1", UID: "u-w1", Key: condition,
		Condition: condition, Message: message,
	}
}

func TestParseAndMatch(t *testing.T) {
	cfg, err := Parse([]byte(`
ignore:
  - resource: Widgets.example.com # case does not matter
    namespace: team-*
    condition: Stalled
    message: "Waiting for .*"
    until: 2026-10-27
    comment: normal during sync
  - check: container-*
    comment: no requests anywhere
  - check: check-error
    key: x
    comment: known broken check
  - check: gateway-references-missing
    key: backend/*
    comment: backends are created later
  - check: check-error
    comment: written by an old triage
`), "konmon.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ignore[0].Source != "konmon.yaml:ignore[0]" {
		t.Errorf("source %q", cfg.Ignore[0].Source)
	}
	cases := []struct {
		f    *checks.Finding
		at   time.Time
		want int // index of the matching rule, -1 none
	}{
		{widget("team-a", "Stalled", `Condition Stalled=True Error: boom`), now, -1}, // message must match
		{widget("team-a", "Stalled", "Waiting for upstream"), now, 0},
		{widget("team-a", "Failed/Stalled", "Waiting for upstream"), now, 0},               // one of the grouped types
		{widget("team-a", "Stalled", "Waiting for upstream"), now.Add(12 * time.Hour), -1}, // expired
		{widget("other", "Stalled", "Waiting for upstream"), now, -1},
		{widget("team-a", "Ready", "Waiting for upstream"), now, -1},
		{&checks.Finding{Check: "container-image-tag", Name: "d"}, now, 1},
		{widget("", "Stalled", "Waiting for x"), now, -1},                                        // cluster-scoped: namespace: team-* does not match
		{&checks.Finding{Check: checks.ErrorCheck, Message: "check conditions failed"}, now, -1}, // a broad rule never hides a failing check
		{&checks.Finding{Check: checks.ErrorCheck, Key: "x"}, now, 2},
		{&checks.Finding{Check: "gateway-references-missing", Key: "backend/d/svc:80"}, now, 3}, // "*" matches "/"
		{&checks.Finding{Check: "gateway-references-missing", Key: "parent/d/gw"}, now, -1},
		{&checks.Finding{Check: checks.ErrorCheck, Key: "y"}, now, -1}, // a check-error rule needs the key
	}
	for i, c := range cases {
		got := -1
		if r := cfg.Ignored(c.f, c.at); r != nil {
			for j := range cfg.Ignore {
				if cfg.Ignore[j] == r {
					got = j
				}
			}
		}
		if got != c.want {
			t.Errorf("case %d: matched rule %d, want %d", i, got, c.want)
		}
	}
	if exp := cfg.Expired(now.Add(12 * time.Hour)); len(exp) != 1 || exp[0] != cfg.Ignore[0] {
		t.Errorf("expired: %v", exp)
	}
	if exp := cfg.Expired(now); len(exp) != 0 {
		t.Errorf("not expired yet on its last day: %v", exp)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"unknown field":   "ignore:\n  - chek: conditions\n    comment: x\n",
		"no matcher":      "ignore:\n  - comment: everything\n",
		"no comment":      "ignore:\n  - check: conditions\n",
		"bad glob":        "ignore:\n  - name: '['\n    comment: x\n",
		"bad regexp":      "ignore:\n  - message: '('\n    comment: x\n",
		"bad until":       "ignore:\n  - check: x\n    until: tomorrow\n    comment: x\n",
		"empty rule":      "ignore:\n  -\n",
		"unknown section": "ignores: []\n",
		"only stars":      "ignore:\n  - check: '*'\n    namespace: '**'\n    comment: x\n",
		"two documents":   "ignore:\n  - check: a\n    comment: x\n---\nignore:\n  - check: b\n    comment: y\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data), "c.yaml"); err == nil {
			t.Errorf("%s: want an error", name)
		} else if !strings.Contains(err.Error(), "c.yaml") {
			t.Errorf("%s: error without file name: %v", name, err)
		}
	}
	if cfg, err := Parse(nil, "empty.yaml"); err != nil || len(cfg.Ignore) != 0 {
		t.Errorf("an empty file is an empty config: %v", err)
	}
}

func TestLoadMerges(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b.yaml")
	if err := os.WriteFile(a, []byte("ignore:\n  - check: a\n    comment: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("ignore:\n  - check: b\n    comment: y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 2 || cfg.Ignore[1].Source != b+":ignore[0]" {
		t.Errorf("merged: %+v", cfg.Ignore)
	}
	if _, err := Load([]string{filepath.Join(dir, "missing.yaml")}); err == nil {
		t.Error("want an error for a missing file")
	}
}

func TestExampleConfig(t *testing.T) {
	cfg, err := Load([]string{"../../examples/konmon.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) == 0 || len(cfg.Acknowledged) == 0 || len(cfg.Escalate) == 0 || len(cfg.Conditions) == 0 {
		t.Error("the example must show every section: ignore, acknowledged, conditions, escalate")
	}
}

func TestConditions(t *testing.T) {
	cfg, err := Parse([]byte(`
conditions:
  Widgets.example.com:
    healthyWhenFalse: [Stalled]
  pods:
    ignoreTypes: [Flaky]
  "*":
    healthyWhenTrue: [Synced]
`), "c.yaml")
	if err != nil {
		t.Fatal(err)
	}
	mixed, err := Parse([]byte("conditions:\n  Widgets.Example.COM: {ignoreTypes: [A]}\n"), "c.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if mixed.Conditions["widgets.example.com"] == nil {
		t.Errorf("the group must be lower case: %v", mixed.Conditions)
	}
	if cfg.Conditions["widgets.example.com"] == nil || cfg.Conditions["pods"] == nil || cfg.Conditions["*"] == nil {
		t.Errorf("keys: %v", cfg.Conditions)
	}
	for name, data := range map[string]string{
		"both polarities": "conditions:\n  pods: {healthyWhenTrue: [A], healthyWhenFalse: [A]}\n",
		"no types":        "conditions:\n  pods: {}\n",
		"empty":           "conditions:\n  pods:\n",
		"empty type":      "conditions:\n  pods: {ignoreTypes: ['']}\n",
		"bad resource":    "conditions:\n  pods/log: {ignoreTypes: [A]}\n",
		"unknown field":   "conditions:\n  pods: {healthyWhenTru: [A]}\n",
		"same type twice": "conditions:\n  pods: {ignoreTypes: [A]}\n  Pods: {ignoreTypes: [B]}\n",
	} {
		if _, err := Parse([]byte(data), "c.yaml"); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}

	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b.yaml")
	if err := os.WriteFile(a, []byte("conditions:\n  pods: {healthyWhenTrue: [A]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("conditions:\n  pods: {healthyWhenTrue: [B]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, err := Load([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(merged.Conditions["pods"].HealthyWhenTrue, ","); got != "A,B" {
		t.Errorf("merged: %s", got)
	}
	if err := os.WriteFile(b, []byte("conditions:\n  pods: {healthyWhenFalse: [A]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{a, b}); err == nil {
		t.Error("want an error for a conflict between files")
	}
}

// A rule written for the quoted message of konmon until 2026-12, and the
// rules ConditionMessage writes now, match the findings of today.
func TestConditionMessageRules(t *testing.T) {
	f := func(reason, message, text string) *checks.Finding {
		return &checks.Finding{
			Check: "conditions", Condition: "Progressing", Message: text,
			Details: map[string]string{"status": "False", "reason": reason, "message": message},
		}
	}
	timedOut := f("ProgressDeadlineExceeded", `ReplicaSet "web-1" has timed out progressing.`,
		`Condition Progressing=False ProgressDeadlineExceeded: ReplicaSet "web-1" has timed out progressing.`)
	other := f("Other", "x", "Condition Progressing=False Other: x")
	prefix := f("ProgressDeadline", "", "Condition Progressing=False ProgressDeadline")
	noReason := f("", "Error syncing", "Condition Progressing=False: Error syncing")
	errReason := f("Error", "x", "Condition Progressing=False Error: x")
	// Stored by an older konmon run (triage --from-db).
	old := f("ProgressDeadlineExceeded", "y", `Condition Progressing=False ProgressDeadlineExceeded "y"`)
	oldNoReason := f("", "z", `Condition Progressing=False  "z"`)
	all := []*checks.Finding{timedOut, other, prefix, noReason, errReason, old, oldNoReason}
	cases := []struct {
		message string
		want    []*checks.Finding
	}{
		{`^Condition Progressing=False ProgressDeadlineExceeded "ReplicaSet \\"web-1\\" has timed out`, []*checks.Finding{timedOut}},
		{`^Condition Progressing=False ProgressDeadlineExceeded `, []*checks.Finding{timedOut, old}}, // written by an old triage
		{ConditionMessage("Progressing", "False", "ProgressDeadlineExceeded"), []*checks.Finding{timedOut, old}},
		{ConditionMessage("Progressing", "False", "ProgressDeadline"), []*checks.Finding{prefix}},
		{ConditionMessage("Progressing", "False", "Error"), []*checks.Finding{errReason}},
		{ConditionMessage("Progressing", "False", ""), []*checks.Finding{noReason, oldNoReason}},
		{`has timed out progressing\.$`, []*checks.Finding{timedOut}},
	}
	for _, c := range cases {
		cfg, err := Parse([]byte("ignore:\n  - message: '"+strings.ReplaceAll(c.message, "'", "''")+"'\n    comment: test\n"), "c.yaml")
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if got, want := cfg.Ignored(x, time.Now()) != nil, slices.Contains(c.want, x); got != want {
				t.Errorf("rule %q on %q: %v, want %v", c.message, x.Message, got, want)
			}
		}
	}
}
