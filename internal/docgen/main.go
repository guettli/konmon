// Command docgen writes the generated parts of the documentation: the CLI
// reference (docs/cli), the table of core checks in docs/checks.md, a page
// per core check (docs/checks) and the nav of these pages in mkdocs.yml. CI
// fails if the committed docs differ: run `mise run docs` after a change.
package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra/doc"

	"github.com/guettli/konmon/cmd"
	"github.com/guettli/konmon/internal/checks"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := cliReference("docs/cli"); err != nil {
		return err
	}
	core := checks.CoreFiles()
	engine, err := checks.Load(core.Sources, nil, checks.Options{})
	if err != nil {
		return err
	}
	if err := checkPages("docs/checks", engine.AllChecks(), core); err != nil {
		return err
	}
	if err := checksTable("docs/checks.md", engine.AllChecks()); err != nil {
		return err
	}
	return siteNav("mkdocs.yml", engine.AllChecks(), "docs/cli")
}

func cliReference(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	root := cmd.Root()
	root.DisableAutoGenTag = true // no date: the output must be stable
	for _, c := range root.Commands() {
		if c.Name() == "completion" {
			c.Hidden = true
		}
	}
	return doc.GenMarkdownTree(root, dir)
}

const (
	beginMarker = "<!-- BEGIN generated checks table: mise run docs -->"
	endMarker   = "<!-- END generated checks table -->"
)

// checksTable replaces the table between the markers in path.
func checksTable(path string, defs []*checks.Definition) error {
	var b bytes.Buffer
	b.WriteString(beginMarker + "\n\n")
	b.WriteString("| Check | Severity | Default | Reports | Parameters (`--check-param`) | From |\n|---|---|---|---|---|---|\n")
	for _, severity := range []string{checks.SeverityCritical, checks.SeverityWarning, checks.SeverityInfo} {
		for _, d := range defs {
			if d.Severity != severity {
				continue
			}
			reports := strings.ReplaceAll(d.Doc.Summary, "|", `\|`)
			from := strings.Join(d.Doc.From, ", ")
			def := "on"
			if !d.EnabledByDefault {
				def = "off"
			}
			fmt.Fprintf(&b, "| [`%s`](checks/%s.md) | %s | %s | %s | %s | %s |\n",
				d.Name, d.Name, d.Severity, def, reports, params(d.Params), from)
		}
	}
	b.WriteString("\n" + endMarker)

	return replaceBetween(path, beginMarker, endMarker, b.String())
}

// params lists the parameters with their defaults: "name=30"; objects and
// lists only by name.
func params(p map[string]any) string {
	names := make([]string, 0, len(p))
	for name := range p {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		switch v := p[name].(type) {
		case map[string]any, []any:
			parts = append(parts, "`"+name+"`")
		default:
			parts = append(parts, fmt.Sprintf("`%s=%v`", name, v))
		}
	}
	return strings.Join(parts, " ")
}

const (
	navBegin = "  # BEGIN generated nav: mise run docs"
	navEnd   = "  # END generated nav"
)

// siteNav writes the nav of the generated pages into the mkdocs.yml of the
// site, between the markers: a page per check, and the CLI reference.
func siteNav(path string, defs []*checks.Definition, cliDir string) error {
	var b bytes.Buffer
	b.WriteString(navBegin + "\n  - Checks:\n      - Overview: checks.md\n")
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(&b, "      - %s: checks/%s.md\n", n, n)
	}
	b.WriteString("  - CLI reference:\n")
	entries, err := os.ReadDir(cliDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		title := strings.ReplaceAll(strings.TrimSuffix(e.Name(), ".md"), "_", " ")
		fmt.Fprintf(&b, "      - %s: %s/%s\n", title, filepath.Base(cliDir), e.Name())
	}
	b.WriteString(navEnd)
	return replaceBetween(path, navBegin, navEnd, b.String())
}

// replaceBetween replaces the text from begin to end (both included) in
// the file at path.
func replaceBetween(path, begin, end, text string) error {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return err
	}
	s := string(data)
	start, stop := strings.Index(s, begin), strings.Index(s, end)
	if start < 0 || stop < start {
		return fmt.Errorf("%s: markers not found: %q, %q", path, begin, end)
	}
	s = s[:start] + text + s[stop+len(end):]
	return os.WriteFile(path, []byte(s), 0o644) //nolint:gosec // a file in the repo, the path is a constant
}
