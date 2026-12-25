package cmd

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/guettli/konmon/internal/checks"
)

func TestExplain(t *testing.T) {
	own := `import { defineCheck } from "konmon";
export default defineCheck({ name: "mine", match: { resources: ["pods"] }, params: { n: 1 }, check() { return []; } });
`
	for name, fsys := range map[string]fstest.MapFS{
		"with doc": {
			"mine.ts": {Data: []byte(own)},
			"mine.md": {Data: []byte("---\nsummary: Pods which are mine\n---\nWhy.\n\n## Parameters\n\n- `n`: how many.\n")},
		},
		"without doc": {"mine.ts": {Data: []byte(own)}},
	} {
		files, err := checks.ReadFiles(fsys, "own")
		if err != nil {
			t.Fatal(err)
		}
		e, err := checks.Load(checks.CoreFiles().Sources, files.Sources, checks.Options{})
		if err != nil {
			t.Fatal(err)
		}
		var mine, core *checks.Definition
		for _, d := range e.AllChecks() {
			switch d.Name {
			case "mine":
				mine = d
			case "csr-pending":
				core = d
			}
		}
		got := explain(mine, "enabled", "v1.2.3")
		want := []string{"# mine\n", "Severity: warning, enabled. Runs on: pods. Source: own/mine.ts.", "- n = 1"}
		if name == "with doc" {
			want = append(want, "Reports Pods which are mine.", "Why.", "- n = 1: how many.")
		} else {
			want = append(want, "has no doc")
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", name, w, got)
			}
		}
		if strings.Contains(got, "github.com") {
			t.Errorf("%s: a user check has no page:\n%s", name, got)
		}
		if got := explain(core, "enabled", "v1.2.3"); !strings.Contains(got, "https://github.com/guettli/konmon/blob/v1.2.3/docs/checks/csr-pending.md") {
			t.Errorf("core check without page link:\n%s", got)
		}
	}
}

func TestExplainOverrideAndDisabled(t *testing.T) {
	own := `import { defineCheck } from "konmon";
export default defineCheck({ name: "csr-pending", match: { resources: ["pods"] }, params: { n: 1 }, check() { return []; } });
`
	files, err := checks.ReadFiles(fstest.MapFS{"csr-pending.ts": {Data: []byte(own)}}, "own")
	if err != nil {
		t.Fatal(err)
	}
	e, err := checks.Load(checks.CoreFiles().Sources, files.Sources, checks.Options{Disabled: []string{"csr-pending"}})
	if err != nil {
		t.Fatal(err)
	}
	var d *checks.Definition
	for _, c := range e.AllChecks() {
		if c.Name == "csr-pending" {
			d = c
		}
	}
	got := explain(d, e.State("csr-pending"), "v1.2.3")
	for _, w := range []string{"disabled", "Source: own/csr-pending.ts.", "has no doc", "The defaults: the check does not run."} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in\n%s", w, got)
		}
	}
	// The page of the core check describes other code.
	if strings.Contains(got, "github.com") {
		t.Errorf("a user check which replaces a core check has no page:\n%s", got)
	}
}
