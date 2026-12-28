package checks

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestUntested(t *testing.T) {
	doc := []byte("---\nsummary: Pods\n---\n## Parameters\n\n- `a`: A.\n- `b`: B.\n")
	for _, tc := range []struct {
		name  string
		tests string // the test file, if any
		opts  Options
		want  []string
	}{
		{"all params set", "check: doc-check\ncases:\n  - {name: x, resource: pods, params: {a: 2}, object: {}}\n  - {name: y, resource: pods, params: {b: y}, object: {}}\n", Options{}, nil},
		{
			"a param not set", "check: doc-check\ncases:\n  - {name: x, resource: pods, params: {a: 2}, object: {}}\n",
			Options{},
			[]string{"core/doc-check.test.yaml: no case sets the parameter b to a value other than its default: add a case which shows its effect"},
		},
		{
			"two params not set", "check: doc-check\ncases:\n  - {name: x, resource: pods, object: {}}\n",
			Options{},
			[]string{"core/doc-check.test.yaml: no case sets the parameters a, b to values other than their defaults: add a case which shows the effect of each"},
		},
		{
			"a param set to its default only", "check: doc-check\ncases:\n  - {name: x, resource: pods, params: {a: 1, b: y}, object: {}}\n",
			Options{},
			[]string{"core/doc-check.test.yaml: no case sets the parameter a to a value other than its default: add a case which shows its effect"},
		},
		{"no test file", "", Options{}, []string{"core/doc-check.ts: a core check needs test cases: core/doc-check.test.yaml"}},
		{"turned off by a flag", "", Options{Disabled: []string{"doc-check"}}, nil},
	} {
		fsys := fstest.MapFS{"doc-check.ts": {Data: []byte(docCheck)}, "doc-check.md": {Data: doc}}
		if tc.tests != "" {
			fsys["doc-check.test.yaml"] = &fstest.MapFile{Data: []byte(tc.tests)}
		}
		files, err := ReadFiles(fsys, "core")
		if err != nil {
			t.Fatal(err)
		}
		e, err := Load(files.Sources, nil, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.Untested(files); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUntestedUnknownCheck(t *testing.T) {
	fsys := fstest.MapFS{
		"doc-check.ts":        {Data: []byte(docCheck)},
		"doc-check.md":        {Data: []byte("---\nsummary: Pods\n---\n## Parameters\n\n- `a`: A.\n- `b`: B.\n")},
		"doc-check.test.yaml": {Data: []byte("check: doc-chek\ncases: []\n")},
	}
	files, err := ReadFiles(fsys, "core")
	if err != nil {
		t.Fatal(err)
	}
	e, err := Load(files.Sources, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`core/doc-check.test.yaml: no check named "doc-chek"`,
		"core/doc-check.ts: a core check needs test cases: core/doc-check.test.yaml",
	}
	if got := e.Untested(files); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestUntestedUserCheck(t *testing.T) {
	// A user check needs no tests, also when it replaces a core check.
	own := `import { defineCheck } from "konmon";
export default defineCheck({ name: "csr-pending", match: { resources: ["pods"] }, params: { x: 1 }, check() { return []; } });
`
	files, err := ReadFiles(fstest.MapFS{"csr-pending.ts": {Data: []byte(own)}}, "own")
	if err != nil {
		t.Fatal(err)
	}
	core := CoreFiles()
	e, err := Load(core.Sources, files.Sources, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Untested(core); len(got) > 0 {
		t.Errorf("got %s", strings.Join(got, "\n"))
	}
}
