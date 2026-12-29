package checks

import (
	"slices"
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
	if d.Text != "Why.\n\n## Fix\n\nDo it." {
		t.Errorf("text %q", d.Text)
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

func TestCoreChecksNeedADoc(t *testing.T) {
	src := Source{Path: "core/doc-check.ts", Code: docCheck}
	_, err := Load([]Source{src}, nil, Options{})
	if err == nil || !strings.Contains(err.Error(), "a core check needs a doc: core/doc-check.md") {
		t.Fatalf("want error, got %v", err)
	}
}

func TestParseDocVariants(t *testing.T) {
	for name, doc := range map[string]string{
		"crlf":              "---\r\nsummary: x\r\n---\r\n## Parameters\r\n\r\n- `a`: A.\r\n",
		"heading spelling":  "---\nsummary: x\n---\n## parameters \n\n- `a`: A.\n",
		"tab continuation":  "---\nsummary: x\n---\n## Parameters\n\n- `a`: A,\n\tand more.\n",
		"heading in fence":  "---\nsummary: x\n---\n```md\n## Parameters\nfoo\n```\n\n## Parameters\n\n- `a`: A.\n",
		"no newline at end": "---\nsummary: x\n---",
	} {
		d, err := ParseDoc([]byte(doc))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if name != "no newline at end" && !strings.HasPrefix(d.Params["a"], "A") {
			t.Errorf("%s: params %#v", name, d.Params)
		}
	}
	for _, tc := range []struct{ doc, err string }{
		{"---\nsummary: x\nfrom: Popeye\n---\n", "from is a list"},
		{"---\nsummary: x\nfrom: [\"\"]\n---\n", "empty entry"},
		{"---\nsummary: a: b\n---\n", "needs quotes"},
	} {
		if _, err := ParseDoc([]byte(tc.doc)); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: want error with %q, got %v", tc.doc, tc.err, err)
		}
	}
}

func TestDocOfJSCheck(t *testing.T) {
	// docCheck has no types: it is JavaScript, too.
	e, err := loadDir(t, fstest.MapFS{
		"doc-check.js": {Data: []byte(docCheck)},
		"doc-check.md": {Data: []byte("---\nsummary: Pods\n---\n## Parameters\n\n- `a`: A.\n- `b`: B.\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.AllChecks()[0].Doc == nil {
		t.Fatal("no doc")
	}
}

func TestDocWithoutCheck(t *testing.T) {
	files, err := ReadFiles(fstest.MapFS{
		"doc-check.ts": {Data: []byte(docCheck)},
		"doc-chek.md":  {Data: []byte("---\nsummary: Pods\n---\n")},
	}, "own")
	if err == nil || !strings.Contains(err.Error(), "own/doc-chek.md: a check doc without a check") {
		t.Fatalf("want error, got %v (%v)", err, files)
	}
}

func TestDocNeedsFileNamedLikeTheCheck(t *testing.T) {
	_, err := loadDir(t, fstest.MapFS{
		"mine.ts": {Data: []byte(docCheck)},
		"mine.md": {Data: []byte("---\nsummary: Pods\n---\n## Parameters\n\n- `a`: A.\n- `b`: B.\n")},
	})
	if err == nil || !strings.Contains(err.Error(), "named like the check: doc-check.ts") {
		t.Fatalf("want error, got %v", err)
	}
}

func TestUserCheckReplacesCoreDoc(t *testing.T) {
	own := `import { defineCheck } from "konmon";
export default defineCheck({ name: "csr-pending", match: { resources: ["pods"] }, check() { return []; } });
`
	for name, fsys := range map[string]fstest.MapFS{
		"without doc": {"csr-pending.ts": {Data: []byte(own)}},
		"with doc": {
			"csr-pending.ts": {Data: []byte(own)},
			"csr-pending.md": {Data: []byte("---\nsummary: Mine\n---\n")},
		},
	} {
		files, err := ReadFiles(fsys, "own")
		if err != nil {
			t.Fatal(err)
		}
		e, err := Load(CoreFiles().Sources, files.Sources, Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		i := slices.IndexFunc(e.AllChecks(), func(d *Definition) bool { return d.Name == "csr-pending" })
		d := e.AllChecks()[i]
		switch {
		case d.Core:
			t.Errorf("%s: the core check was not replaced", name)
		case name == "without doc" && d.Doc != nil:
			t.Errorf("%s: the doc of the core check stayed", name)
		case name == "with doc" && (d.Doc == nil || d.Doc.Summary != "Mine"):
			t.Errorf("%s: doc %#v", name, d.Doc)
		}
	}
}

func TestDocText(t *testing.T) {
	for _, tc := range []struct{ body, text string }{
		{"Why.\n\n## Fix\n\nDo it.", "Why.\n\n## Fix\n\nDo it."},
		{"Why.\n\n## Parameters\n\n- `a`: A.", "Why."},
		{"## Parameters\n\n- `a`: A.\n\n## Fix\n\nDo it.", "## Fix\n\nDo it."},
	} {
		d, err := ParseDoc([]byte("---\nsummary: x\n---\n" + tc.body + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		if d.Text != tc.text {
			t.Errorf("%q: text %q, want %q", tc.body, d.Text, tc.text)
		}
	}
}

func TestPageURL(t *testing.T) {
	d := &Definition{Name: "csr-pending", Core: true, Doc: &Doc{Summary: "CSRs"}}
	for version, want := range map[string]string{
		"v0.1.2":                               "https://github.com/guettli/konmon/blob/v0.1.2/docs/checks/csr-pending.md",
		"dev":                                  "https://github.com/guettli/konmon/blob/main/docs/checks/csr-pending.md",
		"v0.1.3-0.20261224120000-abcdef123456": "https://github.com/guettli/konmon/blob/main/docs/checks/csr-pending.md",
		"v0.1.2+dirty":                         "https://github.com/guettli/konmon/blob/main/docs/checks/csr-pending.md",
	} {
		if got := d.PageURL(version); got != want {
			t.Errorf("%s: %s, want %s", version, got, want)
		}
	}
	if d.Description() != "Reports CSRs." {
		t.Errorf("description %q", d.Description())
	}
	own := &Definition{Name: "mine"}
	if own.PageURL("v0.1.2") != "" || own.Description() != "" {
		t.Error("a user check without doc has no page and no description")
	}
}
