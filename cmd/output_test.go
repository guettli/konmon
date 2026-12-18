package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

func testFinding(check, severity, namespace, name string) checks.Finding {
	return checks.Finding{
		Check: check, Severity: severity,
		GVR:       schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
		Kind:      "Deployment",
		Namespace: namespace, Name: name, UID: namespace + "/" + name,
		Message: "broken",
	}
}

func TestFindingFilter(t *testing.T) {
	warning := testFinding("conditions", "warning", "app-a", "x")
	info := testFinding("container-image-tag", "info", "app-b", "y")
	cluster := testFinding("conditions", "warning", "", "node1")
	critical := testFinding("webhook-service-unavailable", "critical", "app-b", "w")
	checkError := checks.Finding{Check: checks.ErrorCheck, Severity: "warning", Message: "check x failed for 2 objects, e.g. other/z"}

	cases := []struct {
		filter findingFilter
		only   []string
		want   []bool // warning, info, cluster, critical, checkError
	}{
		{findingFilter{}, nil, []bool{true, false, true, true, true}},
		{findingFilter{minSeverity: "info"}, nil, []bool{true, true, true, true, true}},
		{findingFilter{minSeverity: "critical"}, nil, []bool{false, false, false, true, true}},
		{findingFilter{minSeverity: "crit"}, nil, []bool{false, false, false, true, true}},
		{findingFilter{minSeverity: "WARN"}, nil, []bool{true, false, true, true, true}},
		{findingFilter{}, []string{"container-image-tag"}, []bool{true, true, true, true, true}}, // named: shown
		{findingFilter{}, []string{"container-*"}, []bool{true, false, true, true, true}},        // a glob does not name it
		{findingFilter{namespaces: []string{"app-*"}, minSeverity: "info"}, nil, []bool{true, true, false, true, true}},
		{findingFilter{namespaces: []string{"app-b"}}, nil, []bool{false, false, false, true, true}},
	}
	for i, c := range cases {
		for j, f := range []checks.Finding{warning, info, cluster, critical, checkError} {
			if got := c.filter.match(&f, c.only); got != c.want[j] {
				t.Errorf("case %d, finding %d: match = %v, want %v", i, j, got, c.want[j])
			}
		}
	}

	for _, bad := range []findingFilter{
		{minSeverity: "debug", output: "text"},
		{namespaces: []string{"["}, output: "text"},
		{output: "yaml"},
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("want an error for %+v", bad)
		}
	}
}

func TestPrintFindingLines(t *testing.T) {
	a := testFinding("conditions", "warning", "b", "x")
	b := testFinding("conditions", "warning", "a", "x")
	c := testFinding("container-image-tag", "info", "a", "y")
	d := testFinding("node-down", "critical", "", "n")
	u := testFinding("conditions", "warning", "a", "u")
	u.Condition, u.Details = "Ready", map[string]string{"status": "Unknown"}
	g := testFinding("conditions", "info", "a", "g")
	g.Condition, g.Details = "cilium.io/Odd", map[string]string{"status": "False", "polarity": checks.PolarityGuessed}
	var buf bytes.Buffer
	lc := printFindingLines(&buf, []shownFinding{
		{finding: &d, line: "  d"},
		{finding: &c, line: "  c"},
		{finding: &a, line: "  b"},
		{finding: &u, line: "  u"},
		{finding: &g, line: "  g"},
		{finding: &b, line: "  a"},
	}, true, time.Now())
	if lc != (lineCounts{alerting: 4, info: 1, guessed: 1}) {
		t.Errorf("counts %+v", lc)
	}
	if got, want := buf.String(), "INFO    c\nGUESS   g\nUNKNOWN u\nWARN    a\nWARN    b\nCRIT    d\n"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	f := findingFilter{}
	for _, c := range []struct {
		counts lineCounts
		hidden int
		want   string
	}{
		{lineCounts{}, 0, "0 findings"},
		{lineCounts{alerting: 1, info: 2}, 0, "1 finding, 2 info findings"},
		{lineCounts{alerting: 2}, 5, "2 findings, 5 hidden by --min-severity warning"},
		{lineCounts{alerting: 1, guessed: 3}, 0, "1 finding, 3 guessed conditions"},
	} {
		if got := f.countText(c.counts, c.hidden); got != c.want {
			t.Errorf("countText(%+v, %d) = %q, want %q", c.counts, c.hidden, got, c.want)
		}
	}
	// A guessed condition is shown by default, hidden by --min-severity critical.
	if f.belowMin(&g, nil) || !(&findingFilter{minSeverity: "critical"}).belowMin(&g, nil) || !f.belowMin(&c, nil) {
		t.Error("belowMin of a guessed condition")
	}
}

func TestFindingsCommand(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 10, 24, 3, 0, 0, 0, time.UTC)
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, _, err := tx.SyncFindings([]checks.Finding{
			testFinding("container-image-tag", "info", "app-a", "y"),
			testFinding("conditions", "warning", "app-b", "x"),
			testFinding("conditions", "warning", "app-a", "x"),
		}, nil, t0)
		return err
	})
	_ = st.Close()
	if err != nil {
		t.Fatal(err)
	}

	runFindings := func(args ...string) string {
		t.Helper()
		findingsFilter = findingFilter{output: "text"}
		findingsAt = ""
		var out bytes.Buffer
		rootCmd.SetOut(&out)
		rootCmd.SetArgs(append([]string{"findings", "--db", path}, args...))
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	text := runFindings("--at", t0.Add(time.Minute).Format(time.RFC3339))
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "WARN    app-a deployments x broken") ||
		!strings.HasPrefix(lines[1], "WARN    app-b ") ||
		!strings.HasPrefix(lines[2], "2 findings, 1 hidden by --min-severity warning open at ") {
		t.Errorf("unexpected output:\n%s", text)
	}
	text = runFindings("--min-severity", "info", "--at", t0.Add(time.Minute).Format(time.RFC3339))
	lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "INFO    app-a deployments y broken") ||
		!strings.HasPrefix(lines[3], "2 findings, 1 info finding open at ") {
		t.Errorf("unexpected output with --min-severity info:\n%s", text)
	}

	wide := runFindings("-o", "wide", "--at", t0.Add(time.Minute).Format(time.RFC3339))
	if !strings.HasPrefix(wide, "WARN    app-a deployments.apps x broken") {
		t.Errorf("-o wide should show resource.group:\n%s", wide)
	}

	var result findingsResult
	if err := json.Unmarshal([]byte(runFindings("-o", "json", "-n", "app-a", "--min-severity", "info")), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Findings) != 2 || result.Findings[0].Check != "conditions" || result.Findings[0].Resource != "deployments.apps" ||
		!result.Findings[0].FirstSeen.Equal(t0) || result.Findings[1].Severity != "info" {
		t.Errorf("unexpected JSON: %+v", result)
	}

	result = findingsResult{}
	if err := json.Unmarshal([]byte(runFindings("-o", "json", "-n", "app-a")), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Findings) != 1 || result.Hidden != 1 {
		t.Errorf("JSON without info: %+v", result)
	}

	cfgPath := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(cfgPath, []byte("ignore:\n  - namespace: app-b\n    comment: test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	findingsConfigs = nil
	text = runFindings("--at", t0.Add(time.Minute).Format(time.RFC3339), "--config", cfgPath)
	if strings.Contains(text, "app-b") || !strings.Contains(text, "1 finding, 1 hidden by --min-severity warning, 1 ignored open at") {
		t.Errorf("--config should hide app-b:\n%s", text)
	}
	findingsConfigs = nil

	findingsFilter = findingFilter{output: "text"}
	rootCmd.SetArgs([]string{"findings", "--db", filepath.Join(t.TempDir(), "typo.db")})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "no konmon database") {
		t.Errorf("want an error for a missing database, got %v", err)
	}
}

func TestIgnorer(t *testing.T) {
	c := checkFlags{ignoreFindings: []string{"broken"}}
	ig, err := c.ignorer()
	if err != nil {
		t.Fatal(err)
	}
	f := testFinding("conditions", "warning", "a", "x")
	if ig.ignored(&f, time.Now()) == "" {
		t.Error("the regex should match")
	}
	checkError := checks.Finding{Check: checks.ErrorCheck, Message: "check broken failed"}
	if ig.ignored(&checkError, time.Now()) != "" {
		t.Error("a regex must never hide a failing check")
	}
	if _, err := (&checkFlags{ignoreFindings: []string{"("}}).ignorer(); err == nil {
		t.Error("want an error for an invalid regex")
	}
}

func TestConfigConditionsBecomeParam(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("conditions:\n  widgets.example.com: {healthyWhenFalse: [Stalled]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := checkFlags{configs: []string{path}, timeout: time.Second}
	e, _, err := c.engine(slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range e.Checks() {
		if d.Name == "conditions" {
			rules, _ := d.Params["rules"].(map[string]any)
			if _, ok := rules["widgets.example.com"]; !ok {
				t.Errorf("rules param: %v", d.Params["rules"])
			}
		}
	}
	c = checkFlags{configs: []string{path}, params: []string{`conditions.rules={}`}}
	if _, _, err := c.engine(slog.New(slog.DiscardHandler), nil); err == nil {
		t.Error("want an error for --check-param conditions.rules together with a config")
	}
}

func TestConfigConditionsWithOwnConditionsCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "konmon.yaml")
	if err := os.WriteFile(path, []byte("conditions:\n  '*': {healthyWhenFalse: [Ready]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The tests of the core checks start from the defaults, not from the
	// config: an inverted Ready must not make them fail.
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"checks", "test", "--config", path})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("checks test --config: %v\n%s", err, out.String())
	}
	checksFlags = checkFlags{}

	own := filepath.Join(dir, "checks")
	if err := os.Mkdir(own, 0o750); err != nil {
		t.Fatal(err)
	}
	code := `export default { name: "conditions", match: { resources: ["pods"] }, check() { return []; } };`
	if err := os.WriteFile(filepath.Join(own, "conditions.js"), []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	c := checkFlags{configs: []string{path}, dirs: []string{own}, timeout: time.Second}
	if _, _, err := c.engine(slog.New(slog.DiscardHandler), nil); err == nil || !strings.Contains(err.Error(), "conditions section") {
		t.Errorf("want a hint about the conditions section, got %v", err)
	}
}

func TestPrintFindingLinesGroups(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	mk := func(name, group, severity string, age time.Duration) shownFinding {
		f := testFinding("orphaned", severity, "app", name)
		f.Group = group
		f.Since = now.Add(-age)
		return shownFinding{finding: &f, line: "  app x " + name}
	}
	rel := "helm release app/web is not managed"
	shown := []shownFinding{
		mk("a", rel, "info", time.Hour),
		mk("b", rel, "info", 2*time.Hour),
		mk("c", rel, "info", 30*time.Minute),
		mk("d", "helm release app/lonely is not managed", "info", time.Hour), // alone: its own line
		mk("e", "", "info", time.Hour),
		mk("f", rel, "warning", time.Hour), // other severity: not grouped with a, b, c
	}
	var buf bytes.Buffer
	lc := printFindingLines(&buf, shown, true, now)
	if lc.alerting != 1 || lc.info != 5 {
		t.Errorf("counts %+v, want the number of findings", lc)
	}
	want := "INFO    app x d\nINFO    app x e\n" +
		"INFO    helm release app/web is not managed (3 objects) (2h0m0s) [orphaned]\nWARN    app x f\n" +
		"Lines with \"(n objects)\" stand for several findings: --group=false lists each.\n"
	if got := buf.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	buf.Reset()
	if lc := printFindingLines(&buf, shown, false, now); lc.info != 5 || strings.Contains(buf.String(), "objects)") {
		t.Errorf("--group=false must list each finding:\n%s", buf.String())
	}
	first := now.Add(-3 * time.Hour)
	shown[1].firstSeen = first
	shown[0].firstSeen = now
	buf.Reset()
	printFindingLines(&buf, shown, true, now)
	if !strings.Contains(buf.String(), "[orphaned]  [since "+formatTime(first)+"]") {
		t.Errorf("want the oldest firstSeen:\n%s", buf.String())
	}
}

func TestWideIsNotGrouped(t *testing.T) {
	if f := (findingFilter{group: true, output: "wide"}); f.grouped() {
		t.Error("-o wide must not group")
	}
}
