package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditorNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.AddIgnore(&IgnoreRule{Check: "conditions", Resource: "widgets.example.com", Condition: "Stalled", Comment: "normal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Teach("widgets.example.com", HealthyWhenFalse, []string{"Stalled", "Degraded"}); err != nil {
		t.Fatal(err)
	}
	if err := e.AddAcknowledged(&IgnoreRule{Check: "pvc-not-bound", Namespace: "db", Comment: "known, ticket 7"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `# konmon config: ignore rules and condition polarity.
# See https://github.com/guettli/konmon#ignoring-findings-the-config-file

ignore:
  - check: conditions
    resource: widgets.example.com
    condition: Stalled
    comment: normal
conditions:
  widgets.example.com:
    healthyWhenFalse: [Stalled, Degraded]
acknowledged:
  - check: pvc-not-bound
    namespace: db
    comment: known, ticket 7
`
	if string(data) != want {
		t.Errorf("got:\n%s\nwant:\n%s", data, want)
	}
	cfg, err := Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 || len(cfg.Acknowledged) != 1 || cfg.Conditions["widgets.example.com"] == nil {
		t.Errorf("parsed: %+v", cfg)
	}
}

func TestEditorKeepsCommentsAndMovesTypes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	orig := `# my comment
ignore:
  # why this one
  - check: a
    comment: x # inline
conditions:
  widgets.example.com:
    healthyWhenTrue: [Stalled, Synced]
`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Teach("widgets.example.com", HealthyWhenFalse, []string{"Stalled"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Teach("pods", IgnoreTypes, []string{"Flaky"}); err != nil {
		t.Fatal(err)
	}
	if err := e.AddIgnore(&IgnoreRule{Check: "b", Until: "2027-01-31", Comment: "y"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	got := string(data)
	for _, s := range []string{"# my comment", "# why this one", "# inline", "healthyWhenTrue: [Synced]", "healthyWhenFalse: [Stalled]", "ignoreTypes: [Flaky]", "until: \"2027-01-31\""} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in:\n%s", s, got)
		}
	}
	cfg, err := Load([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 2 {
		t.Errorf("rules: %d", len(cfg.Ignore))
	}

	if err := e.AddIgnore(&IgnoreRule{Comment: "no matcher"}); err == nil {
		t.Error("want an error for an invalid rule")
	}
}

func TestEditorRefusesInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("ignor: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenEditor(path); err == nil {
		t.Error("want an error for an invalid file")
	}
}

func TestEditorSymlinkAndCommentsOnly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.yaml")
	if err := os.WriteFile(target, []byte("# note\n# note2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.AddIgnore(&IgnoreRule{Check: "a", Comment: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link must stay a link: %v %v", info, err)
	}
	data, _ := os.ReadFile(target)
	if !strings.HasPrefix(string(data), "# note\n# note2\n") || !strings.Contains(string(data), "check: a") {
		t.Errorf("target:\n%s", data)
	}
}

func TestEditorFlowStyleListBecomesBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("ignore: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"a", "b"} {
		if err := e.AddIgnore(&IgnoreRule{Check: c, Comment: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if want := "ignore:\n  - check: a\n    comment: x\n  - check: b\n    comment: x\n"; string(data) != want {
		t.Errorf("got:\n%s", data)
	}
}

func TestEditorTeachFindsTheKeyInAnyCase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	orig := `conditions:
  Widgets.Example.COM:
    healthyWhenTrue: [Stalled]
`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	// A second key for the same resource type would make the file invalid.
	key, err := e.Teach("widgets.example.com", HealthyWhenFalse, []string{"Stalled"})
	if err != nil {
		t.Fatal(err)
	}
	if key != "Widgets.Example.COM" {
		t.Errorf("key %q", key)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := `conditions:
  Widgets.Example.COM:
    healthyWhenFalse: [Stalled]
`
	if string(data) != want {
		t.Errorf("got:\n%s\nwant:\n%s", data, want)
	}
	if _, err := e.Teach("no/such", HealthyWhenFalse, []string{"Stalled"}); err == nil {
		t.Error("want an error for an invalid resource")
	}
}

// A long message: regex stays on one line. The yaml.Encoder of v4 would
// fold it at 80 columns, in the middle of the value.
func TestEditorLongValueNotWrapped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	message := `^Condition Available=False MinimumReplicasUnavailable(: | \(available |$| ")`
	if err := e.AddIgnore(&IgnoreRule{Check: "conditions", Message: message, Comment: "known"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "    message: '"+message+"'\n") {
		t.Errorf("message is wrapped:\n%s", data)
	}
	// It parses back to the same rule either way, wrapped or not.
	cfg, err := Parse(data, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignore) != 1 || cfg.Ignore[0].Message != message {
		t.Errorf("parsed back: %+v", cfg.Ignore)
	}
}

func TestEditorRemoveRuleAndSetUntil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	in := `# my rules
ignore:
  # the test namespace
  - namespace: test
    comment: test only
  - check: orphaned
    name: old
    until: "2027-01-10"
    comment: snoozed
  - check: csr-pending
    comment: no expiry yet
acknowledged:
  - name: db # ticket 7
    until: "2027-01-10"
    comment: known
`
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := e.Rules()
	if err != nil {
		t.Fatal(err)
	}
	sources := make([]string, 0, len(refs))
	for _, r := range refs {
		sources = append(sources, r.List+" "+r.Rule.Source)
	}
	want := []string{
		"ignore " + path + ":ignore[0]", "ignore " + path + ":ignore[1]", "ignore " + path + ":ignore[2]",
		"acknowledged " + path + ":acknowledged[0]",
	}
	if strings.Join(sources, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q", sources)
	}
	// The refs stay valid after a rule before them is removed.
	if err := e.RemoveRule(refs[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.SetUntil(refs[1], "2027-03-01"); err != nil {
		t.Fatal(err)
	}
	if err := e.SetUntil(refs[2], "2027-02-01"); err != nil {
		t.Fatal(err)
	}
	if err := e.SetUntil(refs[3], ""); err != nil {
		t.Fatal(err)
	}
	if err := e.RemoveRule(refs[0]); err == nil {
		t.Error("removed a rule twice")
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := `# my rules
ignore:
  - check: orphaned
    name: old
    until: "2027-03-01"
    comment: snoozed
  - check: csr-pending
    until: "2027-02-01"
    comment: no expiry yet
acknowledged:
  - name: db # ticket 7
    comment: known
`
	if string(data) != got {
		t.Errorf("got:\n%s\nwant:\n%s", data, got)
	}
	if refs[1].Rule.Until != "2027-03-01" || refs[3].Rule.Until != "" {
		t.Errorf("the rules of the refs: %q %q", refs[1].Rule.Until, refs[3].Rule.Until)
	}
}

func TestEditorRemoveLastRuleKeepsKeyComment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	in := `ignore: # the list
  - namespace: gone
    until: 2027-01-31 # ticket 9
    comment: x
acknowledged:
  - namespace: db
    until: 2027-01-31 # ticket 7
    comment: y
`
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := e.Rules()
	if err != nil {
		t.Fatal(err)
	}
	if refs[0].Rule.Until != "2027-01-31" {
		t.Errorf("an unquoted date: %q", refs[0].Rule.Until)
	}
	if got := e.Source(refs[1]); got != path+":acknowledged[0]" {
		t.Errorf("source: %s", got)
	}
	if err := e.RemoveRule(refs[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.SetUntil(refs[1], "2027-06-30"); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `ignore: [] # the list
acknowledged:
  - namespace: db
    until: "2027-06-30" # ticket 7
    comment: y
`
	if string(data) != want {
		t.Errorf("got:\n%s\nwant:\n%s", data, want)
	}
}

func TestEditorSourceAfterRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("ignore:\n  - namespace: a\n    comment: a\n  - namespace: b\n    comment: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEditor(path)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := e.Rules()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.RemoveRule(refs[0]); err != nil {
		t.Fatal(err)
	}
	if got := e.Source(refs[1]); got != path+":ignore[0]" {
		t.Errorf("got %s, want ignore[0]", got)
	}
	if refs[1].Rule.Source != path+":ignore[1]" {
		t.Errorf("the source as read: %s", refs[1].Rule.Source)
	}
}
