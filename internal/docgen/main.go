// Command docgen writes the generated parts of the documentation: the CLI
// reference (docs/cli), the table of core checks in docs/checks.md and a
// page per core check (docs/checks). CI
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
	return checksTable("docs/checks.md", engine.AllChecks())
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

	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return err
	}
	text := string(data)
	start, end := strings.Index(text, beginMarker), strings.Index(text, endMarker)
	if start < 0 || end < start {
		return fmt.Errorf("%s: markers not found", path)
	}
	text = text[:start] + b.String() + text[end+len(endMarker):]
	return os.WriteFile(path, []byte(text), 0o644) //nolint:gosec // a doc in the repo, the path is a constant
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
