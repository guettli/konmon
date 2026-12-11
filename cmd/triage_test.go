package cmd

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
)

func conditionFinding(namespace, name, condition, status, reason string) *checks.Finding {
	return &checks.Finding{
		Check: "conditions", Severity: "warning",
		GVR:       schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"},
		Namespace: namespace, Name: name, UID: namespace + "/" + name, Key: condition, Condition: condition,
		Message: "Condition " + condition + "=" + status + " " + reason + ` "x"`,
		Details: map[string]string{"status": status, "reason": reason},
	}
}

func newTriage(t *testing.T, path, input string, findings ...*checks.Finding) (*triageSession, *bytes.Buffer) {
	t.Helper()
	editor, err := config.OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &triageSession{
		ctx: context.Background(), in: bufio.NewReader(strings.NewReader(input)), out: &out,
		editor: editor, base: &config.Config{}, all: findings, universe: findings,
		now: time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC),
	}, &out
}

// runTriage runs triage with the answers as lines (no terminal).
func runTriage(t *testing.T, path, input string, findings ...*checks.Finding) string {
	t.Helper()
	s, out := newTriage(t, path, input, findings...)
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestTriage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	stalled := []*checks.Finding{
		conditionFinding("team-a", "w1", "Stalled", "True", "Waiting"),
		conditionFinding("team-b", "w2", "Stalled", "True", "Waiting"),
	}
	degraded := conditionFinding("team-a", "w3", "Degraded", "True", "Broken")
	image := &checks.Finding{
		Check: "container-image-tag", Severity: "info",
		GVR:       schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
		Namespace: "dev", Name: "d", UID: "d", Key: "c", Message: "container c uses image x:latest",
	}
	pvc := &checks.Finding{
		Check: "pvc-not-bound", Severity: "warning",
		GVR:       schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"},
		Namespace: "db", Name: "data", UID: "p", Message: "PVC is Pending",
	}
	// Groups: Stalled (2, health), Degraded, pvc-not-bound, then hygiene.
	input := strings.Join([]string{
		"f",                                // Stalled: healthy when False, for widgets.example.com
		"x", "i", "3", "c", "known broken", // Degraded: unknown keys are asked again; rung 3 = everywhere, then its comment
		"k", "c", "ticket 7", // pvc: acknowledged, with a comment
		"s", // image: snooze 7 days
	}, "\n") + "\n"
	out := runTriage(t, path, input, append(stalled, degraded, pvc, image)...)
	for _, want := range []string{
		"5 findings in 4 groups",
		"[1/4] conditions  widgets.example.com  Stalled=True Waiting",
		"Note: the current status True is unhealthy by this rule",
		"If widgets.example.com comes from a public project, please tell the maintainers",
		"https://github.com/guettli/konmon/issues/new?",
		`Unknown answer "x".`,
		"Press the number of what to ignore, 1-",
		"Ignored these findings everywhere. c) comment  u) undo",
		"Comment saved.",
		"Saved 4 changes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output:\n%s", want, out)
		}
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if r := cfg.Conditions["widgets.example.com"]; r == nil || strings.Join(r.HealthyWhenFalse, ",") != "Stalled" {
		t.Errorf("conditions: %+v", cfg.Conditions)
	}
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	if r := cfg.Ignored(degraded, now); r == nil || r.Comment != "known broken" || r.Until != "" {
		t.Errorf("degraded rule: %+v", r)
	}
	if cfg.Ignored(stalled[0], now) != nil {
		t.Error("stalled must not be ignored, only taught")
	}
	if r := cfg.IsAcknowledged(pvc, now); r == nil || r.Comment != "ticket 7" {
		t.Errorf("pvc acknowledged: %+v", r)
	}
	if r := cfg.Ignored(image, now); r == nil || r.Until != "2026-11-03" || r.Comment != "triage 2026-10-27: snoozed" {
		t.Errorf("image snooze: %+v", r)
	}

	// A second run asks only about Stalled=True: taught healthy when False,
	// it is still a problem. Everything else is covered.
	out = runTriage(t, path, "", append(stalled, degraded, pvc, image)...)
	if !strings.Contains(out, "[1/4] conditions  widgets.example.com  Stalled=True") || strings.Contains(out, "[2/4]") ||
		strings.Contains(out, "[3/4]") || strings.Contains(out, "[4/4]") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestTriageLadderCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	findings := []*checks.Finding{
		conditionFinding("team-a", "w1", "Stalled", "True", "Waiting"),
		conditionFinding("team-a", "w2", "Stalled", "True", "Waiting"),
		conditionFinding("team-a", "w3", "Stalled", "False", "Other"),
		conditionFinding("team-b", "w4", "Ready", "False", "X"),
	}
	out := runTriage(t, path, "q\n", findings...)
	for _, want := range []string{
		"1) only team-a/w1",
		"2) these findings in namespace team-a",
		"hides 2\n",
		"condition Stalled of widgets.example.com, any status and reason",
		"hides 3  (+1 more)",
		"every conditions finding of widgets.example.com",
		"hides 4  (+2 more)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if _, err := os.Stat(path); err == nil {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), "ignore:") {
			t.Errorf("cancel must not write a rule:\n%s", data)
		}
	}
}

func TestTriageTaughtButStillUnhealthyIsAsked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("conditions:\n  widgets.example.com: {healthyWhenTrue: [Ready]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ready=False is a real problem although Ready is taught: triage must ask.
	out := runTriage(t, path, "n\n", conditionFinding("a", "w1", "Ready", "False", "Down"))
	if !strings.Contains(out, "[1/1]") {
		t.Errorf("the group must be shown:\n%s", out)
	}
	cfg := &config.Config{Conditions: map[string]*config.ConditionRules{
		"*":                   {HealthyWhenFalse: []string{"Ready"}},
		"widgets.example.com": {HealthyWhenTrue: []string{"Ready"}},
	}}
	g := &triageGroup{check: "conditions", resource: "widgets.example.com", condition: "Ready", status: "False"}
	if healthyByPolarity(cfg, g) {
		t.Error("the rule of the resource wins over *")
	}
	g.status = "True"
	if !healthyByPolarity(cfg, g) {
		t.Error("Ready=True is healthy by the rule of the resource")
	}
}

func TestTriageCheckErrorLadder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	f := &checks.Finding{Check: checks.ErrorCheck, Severity: "warning", Key: "boom", Message: "check boom failed"}
	out := runTriage(t, path, "q\n", f)
	if !strings.Contains(out, "1) only failures of check boom") || strings.Contains(out, "every finding of check") {
		t.Errorf("ladder for a check-error:\n%s", out)
	}
}

func TestTriageSnoozeCheckErrorOnlyThatCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	boom := &checks.Finding{Check: checks.ErrorCheck, Severity: "warning", Key: "boom", Message: "check boom failed"}
	bang := &checks.Finding{Check: checks.ErrorCheck, Severity: "warning", Key: "bang", Message: "check bang failed"}
	out := runTriage(t, path, "s\nq\n", boom, bang)
	if !strings.Contains(out, "[1/2]") {
		t.Errorf("want one group per failing check:\n%s", out)
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 || cfg.Ignore[0].Key == "" {
		t.Fatalf("rules: %+v", cfg.Ignore)
	}
	other := &checks.Finding{Check: checks.ErrorCheck, Key: "my-new-check", Message: "check my-new-check failed"}
	if cfg.Ignored(other, time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)) != nil {
		t.Errorf("the snooze hides another failing check: %+v", cfg.Ignore[0])
	}
}

func TestTriageSnoozeFor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	s, out := newTriage(t, path, "s\n", conditionFinding("a", "w1", "Ready", "False", "Down"))
	s.snooze = "3d"
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "s) snooze 3d") || !strings.Contains(out.String(), "Snoozed until 2026-10-30.") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := parseUntil("2020-01-01", s.now); err == nil || err.Error() != "that day is in the past" {
		t.Errorf("past day: %v", err)
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 || cfg.Ignore[0].Until != "2026-10-30" {
		t.Errorf("rules: %+v", cfg.Ignore)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode of a new file: %v", info.Mode())
	}
}

func TestTriageDefaultConfigFile(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	editor, configs, err := openTriageConfig(&out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if editor.Path() != defaultConfigFile || len(configs) != 1 || configs[0] != defaultConfigFile {
		t.Fatalf("target %q, configs %v", editor.Path(), configs)
	}
	if !strings.Contains(out.String(), "Created .konmon.yaml") {
		t.Errorf("the user is not told about the new file:\n%s", out.String())
	}
	data, err := os.ReadFile(defaultConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# konmon config") {
		t.Errorf("content of the new file:\n%s", data)
	}
	// It is read like any config file, and a second run does not report it
	// again or lose its content.
	if _, err := config.Load(configs); err != nil {
		t.Fatal(err)
	}
	if err := editor.AddIgnore(&config.IgnoreRule{Check: "orphaned", Comment: "fine"}); err != nil {
		t.Fatal(err)
	}
	if err := editor.Save(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, _, err := openTriageConfig(&out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "" {
		t.Errorf("an existing file is reported as created:\n%s", out.String())
	}
	cfg, err := config.Load(configs)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 {
		t.Errorf("rules of the existing file: %+v", cfg.Ignore)
	}
}

// The answers go to the last --config; a missing one is created, too.
func TestTriageConfigTargetIsTheLastFile(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared.yaml")
	if err := os.WriteFile(shared, []byte("ignore:\n  - check: orphaned\n    comment: fine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "prod.yaml")
	var out bytes.Buffer
	editor, configs, err := openTriageConfig(&out, []string{shared, target})
	if err != nil {
		t.Fatal(err)
	}
	if editor.Path() != target || len(configs) != 2 {
		t.Fatalf("target %q, configs %v", editor.Path(), configs)
	}
	if !strings.Contains(out.String(), "Created "+target) {
		t.Errorf("output:\n%s", out.String())
	}
	cfg, err := config.Load(configs)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 {
		t.Errorf("rules of both files: %+v", cfg.Ignore)
	}
}

func TestTriageBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	odd := conditionFinding("a", "w2", "Weird[*]", "False", "X")
	findings := []*checks.Finding{
		conditionFinding("a", "w1", "Ready", "False", "Down"),
		odd,
		{Check: checks.ErrorCheck, Key: "boom", Message: "check boom failed"},
	}
	editor, err := config.OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	s := &triageSession{ctx: context.Background(), out: &out, editor: editor, base: &config.Config{}, all: findings, universe: findings, now: now}
	if err := s.baseline("90d"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "added 2 ignore rules") || !strings.Contains(out.String(), "expiring after 2027-01-25") ||
		!strings.Contains(out.String(), "Not baselined: 1 finding") {
		t.Errorf("output:\n%s", out.String())
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ignored(findings[0], now) == nil || cfg.Ignored(odd, now) == nil || cfg.Ignored(findings[2], now) != nil {
		t.Errorf("rules: %+v", cfg.Ignore)
	}
	other := conditionFinding("a", "w2", "Weird*", "False", "X") // the unquoted glob Weird[*] would match it
	if cfg.Ignored(other, now) != nil {
		t.Error("glob characters of a key must be quoted")
	}
	if cfg.Ignore[0].Comment != "baseline 2026-10-27" {
		t.Errorf("comment %q", cfg.Ignore[0].Comment)
	}
	if err := s.baseline("2020-01-01"); err == nil {
		t.Error("want an error for a date in the past")
	}

	// Nothing new (the real flow drops ignored findings first), and
	// acknowledged findings are never baselined.
	out.Reset()
	s.all = nil
	if err := s.baseline("90d"); err != nil || !strings.Contains(out.String(), "Baseline: no new findings.") {
		t.Errorf("no findings: %v\n%s", err, out.String())
	}
	out.Reset()
	f := conditionFinding("b", "w9", "Ready", "False", "Down")
	s.all = []*checks.Finding{f}
	s.base = &config.Config{Acknowledged: []*config.IgnoreRule{{Namespace: "b", Comment: "known"}}}
	if err := s.base.Acknowledged[0].Compile(); err != nil {
		t.Fatal(err)
	}
	if err := s.baseline("90d"); err != nil || !strings.Contains(out.String(), "Not baselined: 1 finding") {
		t.Errorf("acknowledged: %v\n%s", err, out.String())
	}
}

func TestTriageSaysWhenCountsArePartial(t *testing.T) {
	editor, err := config.OpenEditor(filepath.Join(t.TempDir(), "konmon.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f := conditionFinding("team-a", "w1", "Stalled", "True", "Waiting")
	var out bytes.Buffer
	s := &triageSession{
		ctx: context.Background(), in: bufio.NewReader(strings.NewReader("q\n")), out: &out,
		editor: editor, base: &config.Config{}, all: []*checks.Finding{f}, universe: []*checks.Finding{f},
		now: time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC), partial: true,
	}
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "(counts may be too low: not everything could be listed)") {
		t.Errorf("no note about partial counts:\n%s", out.String())
	}
}

func TestTriageWalksAGroupObjectByObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	orphan := func(name string) *checks.Finding {
		return &checks.Finding{
			Check: "orphaned", Severity: "info",
			GVR:       schema.GroupVersionResource{Version: "v1", Resource: "secrets"},
			Namespace: "app", Name: name, UID: name, Message: "not managed by a controller or GitOps tool",
		}
	}
	findings := []*checks.Finding{orphan("a"), orphan("b"), orphan("c")}
	input := strings.Join([]string{
		"1", "c", "made by the backup job", // only app/a
		"1", "c", "rotated by hand, ticket 9", // only app/b
		"n", // leave app/c
	}, "\n") + "\n"
	out := runTriage(t, path, input, findings...)
	for _, want := range []string{
		"3 findings in 1 group",
		"1) only app/a",
		"2 findings of this group left.",
		"1) only app/b",
		"2) these findings in namespace app                              hides 2\n",
		"1 finding of this group left.",
		"e.g. app/c",
		"Saved 2 changes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	if r := cfg.Ignored(findings[0], now); r == nil || r.Comment != "made by the backup job" || r.Until != "" {
		t.Errorf("a: %+v", r)
	}
	if r := cfg.Ignored(findings[1], now); r == nil || r.Comment != "rotated by hand, ticket 9" || r.Until != "" {
		t.Errorf("b: %+v", r)
	}
	if r := cfg.Ignored(findings[2], now); r != nil {
		t.Errorf("c must stay reported: %+v", r)
	}
}

func TestTriageGroupShowsOnlyFindingsStillOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	waiting := func(namespace, name, reason string) *checks.Finding {
		return &checks.Finding{
			Check: "pod-container-waiting", Severity: "warning",
			GVR:       schema.GroupVersionResource{Version: "v1", Resource: "pods"},
			Namespace: namespace, Name: name, UID: name, Key: "c", Message: "container c is waiting: " + reason,
			Details: map[string]string{"reason": reason},
		}
	}
	// Two groups by reason, the larger first. Ignoring it in namespace app
	// also hides the second group's finding in app.
	findings := []*checks.Finding{
		waiting("app", "p1", "ImagePullBackOff"),
		waiting("b", "p2", "ImagePullBackOff"),
		waiting("c", "p3", "ImagePullBackOff"),
		waiting("app", "p4", "CrashLoopBackOff"),
		waiting("other", "p5", "CrashLoopBackOff"),
	}
	out := runTriage(t, path, "2\nn\nn\n", findings...)
	i := strings.Index(out, "[2/2]")
	if i < 0 {
		t.Fatalf("no second group:\n%s", out)
	}
	second := out[i:]
	for _, want := range []string{"1 finding in 1 namespace", "e.g. other/p5"} {
		if !strings.Contains(second, want) {
			t.Errorf("missing %q in the second group:\n%s", want, second)
		}
	}
	if strings.Contains(second, "app/p4") {
		t.Errorf("the second group shows app/p4, which is already ignored:\n%s", second)
	}
}

func TestTriageUndo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	stalled := conditionFinding("a", "w1", "Stalled", "True", "Waiting")
	degraded := conditionFinding("a", "w2", "Degraded", "True", "Broken")
	// Groups: Degraded, Stalled. Teach Degraded for all resources, undo it
	// in the next group: Degraded is asked again. Then ignore it, undo in
	// the next group, and keep it instead.
	input := strings.Join([]string{"T", "u", "u", "3", "u", "k", "c", "ticket 1", "n"}, "\n") + "\n"
	out := runTriage(t, path, input, stalled, degraded)
	for _, want := range []string{
		"Added to conditions.*.healthyWhenTrue: Degraded (for ALL resources). u) undo",
		"u) undo the last answer: Taught Degraded healthyWhenTrue (for ALL resources) [1/2]",
		"c) comment or u) undo the last answer: Ignored these findings everywhere [1/2]",
		"Undone.",
		"Nothing to undo.",
		"Saved 1 change",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "Degraded=True Broken   ("); n != 3 {
		t.Errorf("Degraded shown %d times, want 3:\n%s", n, out)
	}
	cfg, err := config.Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	if len(cfg.Conditions) != 0 || len(cfg.Ignore) != 0 {
		t.Errorf("undone answers are left: %+v %+v", cfg.Conditions, cfg.Ignore)
	}
	if r := cfg.IsAcknowledged(degraded, now); r == nil || r.Comment != "ticket 1" {
		t.Errorf("degraded: %+v", r)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "# konmon config") {
		t.Errorf("the header is lost:\n%s", data)
	}
}

func TestTriageKeysOnTheFirstMenu(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	image := &checks.Finding{
		Check: "container-image-tag", Severity: "info",
		GVR:       schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
		Namespace: "dev", Name: "d", UID: "d", Key: "c", Message: "container c uses image x:latest",
	}
	out := runTriage(t, path, "t\n9\nc\nq\n", image)
	for _, want := range []string{
		"Only conditions findings can be taught.",
		"There is no 9) here.",
		"No rule to comment",
		"No changes.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Healthy is") {
		t.Errorf("teach offered for a finding which is no condition:\n%s", out)
	}
}

func TestTriageRawKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	f := conditionFinding("a", "w1", "Stalled", "True", "Waiting")
	g := conditionFinding("a", "w2", "Degraded", "True", "Broken")
	s, out := newTriage(t, path, "", f, g, conditionFinding("a", "w3", "Other", "True", "X"))
	// What one read of the terminal returns. Groups: Degraded, Other,
	// Stalled. An arrow key (ESC [ A) is one unknown answer, space is next,
	// ä is one unknown answer, Enter is no answer, of a paste only the
	// first key counts (F teaches Other for all resources), Ctrl-C quits
	// (k after it is not read).
	reads := []string{"\x1b[A", " ", "\xc3\xa4", "\r", "Fkk", "\x03", "k"}
	s.rawKey = func() (byte, error) {
		if len(reads) == 0 {
			return 0, io.EOF
		}
		s.in = bufio.NewReader(strings.NewReader(reads[0]))
		reads = reads[1:]
		return s.in.ReadByte()
	}
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"conditions.*.healthyWhenFalse: Other (for ALL resources)", "Saved 1 change"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if n := strings.Count(out.String(), "Unknown answer that key."); n != 2 {
		t.Errorf("%d unknown answers, want 2:\n%s", n, out)
	}
	if strings.Contains(out.String(), "Kept") || len(reads) != 1 {
		t.Errorf("a pasted key is taken, or Ctrl-C does not quit:\n%s", out)
	}
}

// Undo back to the start writes the file as it was, not formatted again.
func TestTriageUndoKeepsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	orig := "# mine\nignore:\n    - check: orphaned   # spaced\n      comment: fine\n\n    - check: x\n      comment: y\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	out := runTriage(t, path, "1\nu\nq\n", conditionFinding("a", "w1", "Ready", "False", "Down"),
		conditionFinding("a", "w2", "Stalled", "True", "Waiting"))
	if !strings.Contains(out, "No changes.") {
		t.Errorf("output:\n%s", out)
	}
	if data, _ := os.ReadFile(path); string(data) != orig {
		t.Errorf("the file changed:\n%s", data)
	}
}

func TestTriageSaysWhatMinSeverityHides(t *testing.T) {
	s, out := newTriage(t, filepath.Join(t.TempDir(), "konmon.yaml"), "q\n", conditionFinding("a", "w1", "Ready", "False", "Down"))
	s.hidden = 3
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "3 findings hidden by --min-severity warning (--min-severity info: also best practice).") {
		t.Errorf("output:\n%s", out)
	}
	if !strings.Contains(out.String(), "Ready=False Down   (warning)") {
		t.Errorf("the group header shows its severity:\n%s", out)
	}
}
