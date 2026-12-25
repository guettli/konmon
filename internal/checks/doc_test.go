package checks

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestParseDoc(t *testing.T) {
	d, err := ParseDoc([]byte("---\nsummary: \"Pods which wait: forever\"\nfrom: [k8sgpt, Popeye]\n---\n\nWhy.\n\n" +
		"## Parameters\n\n- `a`: the first,\n  on two lines.\n- `b`: the second.\n\n## Fix\n\nDo it.\n"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Summary != "Pods which wait: forever" {
		t.Errorf("summary %q", d.Summary)
	}
	if strings.Join(d.From, ",") != "k8sgpt,Popeye" {
		t.Errorf("from %v", d.From)
	}
	if d.Params["a"] != "the first, on two lines." || d.Params["b"] != "the second." || len(d.Params) != 2 {
		t.Errorf("params %#v", d.Params)
	}
	if !strings.HasPrefix(d.Body, "Why.") || !strings.HasSuffix(d.Body, "Do it.") {
		t.Errorf("body %q", d.Body)
	}
}

func TestParseDocErrors(t *testing.T) {
	for _, tc := range []struct{ doc, err string }{
		{"Just text.\n", "no front matter"},
		{"---\nsummary: x\n", "not closed"},
		{"---\n---\nBody.\n", "summary is missing"},
		{"---\nsummary: x.\n---\n", "must not end with a period"},
		{"---\nsummary: x\nseverity: info\n---\n", "unknown field"},
		{"---\nsummary: x\n---\n## Parameters\n\nSome text.\n", "unexpected line"},
		{"---\nsummary: x\n---\n## Parameters\n\n- a: no backticks\n", "is not"},
		{"---\nsummary: x\n---\n## Parameters\n\n- `a`: one\n- `a`: two\n", "explained twice"},
		{"---\nsummary: x\n---\n## Parameters\n\n## Fix\n", "without parameters"},
		{"---\nsummary: x\n---\n## Parameters\n\n- `a`: one\n\n## Parameters\n\n- `b`: two\n", "more than one"},
	} {
		_, err := ParseDoc([]byte(tc.doc))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: want error with %q, got %v", tc.doc, tc.err, err)
		}
	}
}

const docCheck = `import { defineCheck } from "konmon";
export default defineCheck({
  name: "doc-check",
  match: { resources: ["pods"] },
  params: { a: 1, b: "x" },
  check() { return []; },
});
`

func loadDir(t *testing.T, fsys fstest.MapFS) (*Engine, error) {
	t.Helper()
	files, err := ReadFiles(fsys, "own")
	if err != nil {
		t.Fatal(err)
	}
	return Load(nil, files.Sources, Options{})
}

func TestDocIsLoadedWithItsCheck(t *testing.T) {
	e, err := loadDir(t, fstest.MapFS{
		"doc-check.ts": {Data: []byte(docCheck)},
		"doc-check.md": {Data: []byte("---\nsummary: Pods\nfrom: [Popeye]\n---\n## Parameters\n\n- `a`: A.\n- `b`: B.\n")},
		// Not a doc: no check of that name.
		"README.md": {Data: []byte("# My checks\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := e.AllChecks()[0]
	if d.Doc == nil || d.Doc.Summary != "Pods" || d.Doc.Params["b"] != "B." {
		t.Fatalf("doc %#v", d.Doc)
	}
}

func TestCheckWithoutDoc(t *testing.T) {
	e, err := loadDir(t, fstest.MapFS{"doc-check.ts": {Data: []byte(docCheck)}})
	if err != nil {
		t.Fatal(err)
	}
	if d := e.AllChecks()[0]; d.Doc != nil {
		t.Fatalf("doc %#v", d.Doc)
	}
}

func TestDocMustExplainTheParams(t *testing.T) {
	for _, tc := range []struct{ params, err string }{
		{"", "not explained in ## Parameters: a, b"},
		{"## Parameters\n\n- `a`: A.\n", "not explained in ## Parameters: b"},
		{"## Parameters\n\n- `a`: A.\n- `b`: B.\n- `c`: C.\n", "parameters the check does not have: c (have: a, b)"},
	} {
		_, err := loadDir(t, fstest.MapFS{
			"doc-check.ts": {Data: []byte(docCheck)},
			"doc-check.md": {Data: []byte("---\nsummary: Pods\n---\n" + tc.params)},
		})
		if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "own/doc-check.md") {
			t.Errorf("%q: want error with %q, got %v", tc.params, tc.err, err)
		}
	}
}

func TestCoreDocs(t *testing.T) {
	e, err := Load(CoreFiles().Sources, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range e.AllChecks() {
		if d.Name == "csr-pending" && d.Doc == nil {
			t.Error("csr-pending has no doc")
		}
	}
}
