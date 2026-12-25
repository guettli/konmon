package checks

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// Doc is the documentation of a check: NAME.md next to NAME.ts.
//
//	---
//	summary: Pods which ...
//	from: [k8sgpt]
//	---
//
//	Why it matters, in Markdown.
//
//	## Parameters
//
//	- `olderThanSeconds`: report a request when it waits longer than this.
//
// The values (severity, parameter defaults) stay in the check: the doc only
// explains them, so the two cannot disagree.
type Doc struct {
	// Summary is one sentence without the final period: what the check
	// reports ("Pods which ...").
	Summary string
	// From are the projects the check was ported from.
	From []string
	// Body is the Markdown after the front matter.
	Body string
	// Text is Body without the parameters section.
	Text string
	// Params explains the parameters, by name.
	Params map[string]string
}

type docFrontMatter struct {
	Summary string   `json:"summary"`
	From    []string `json:"from"`
}

const frontMatterDelim = "---"

// paramsHeading starts the section which explains the parameters.
const paramsHeading = "## Parameters"

// paramItem is one parameter in the parameters section: "- `name`: text".
var paramItem = regexp.MustCompile("^- `([^`]+)`: (.+)$")

// ParseDoc parses NAME.md of a check.
func ParseDoc(data []byte) (*Doc, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, frontMatterDelim+"\n")
	if !ok {
		return nil, errors.New("no front matter: the file must start with ---")
	}
	// The closing --- may be the last line, without a newline.
	fm, body, ok := strings.Cut("\n"+rest+"\n", "\n"+frontMatterDelim+"\n")
	if !ok {
		return nil, errors.New("front matter is not closed with ---")
	}
	var meta docFrontMatter
	if err := yaml.UnmarshalStrict([]byte(fm), &meta); err != nil {
		return nil, fmt.Errorf("front matter: %w (a value with \": \" needs quotes; from is a list: [k8sgpt])", err)
	}
	if slices.Contains(meta.From, "") {
		return nil, errors.New("front matter: from has an empty entry")
	}
	meta.Summary = strings.TrimSpace(meta.Summary)
	switch {
	case meta.Summary == "":
		return nil, errors.New("front matter: summary is missing")
	case strings.Contains(meta.Summary, "\n"):
		return nil, errors.New("front matter: summary must be one line")
	case strings.HasSuffix(meta.Summary, "."):
		return nil, errors.New("front matter: summary must not end with a period")
	}
	d := &Doc{Summary: meta.Summary, From: meta.From, Body: strings.TrimSpace(body), Params: map[string]string{}}
	if err := d.parseParams(); err != nil {
		return nil, err
	}
	return d, nil
}

// parseParams reads the parameters section: a list of "- `name`: text",
// an item may continue on indented lines. The next heading ends it.
func (d *Doc) parseParams() error {
	lines := strings.Split(d.Body, "\n")
	// Lines in fenced code blocks are no headings.
	var fenced bool
	heading := make([]bool, len(lines))
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		heading[i] = !fenced && strings.HasPrefix(line, "#")
		if heading[i] && strings.EqualFold(strings.TrimSpace(line), paramsHeading) {
			if start >= 0 {
				return errors.New("more than one " + paramsHeading + " section")
			}
			start = i
		}
	}
	d.Text = d.Body
	if start < 0 {
		return nil
	}
	end := len(lines)
	if i := slices.Index(heading[start+1:], true); i >= 0 {
		end = start + 1 + i
	}
	d.Text = strings.TrimSpace(strings.Join(slices.Concat(lines[:start], lines[end:]), "\n"))
	var last string
	for _, line := range lines[start+1 : end] {
		switch {
		case strings.TrimSpace(line) == "":
			last = ""
		case strings.HasPrefix(line, "- "):
			m := paramItem.FindStringSubmatch(line)
			if m == nil {
				return fmt.Errorf("%s: %q is not \"- `name`: text\"", paramsHeading, line)
			}
			if _, dup := d.Params[m[1]]; dup {
				return fmt.Errorf("%s: parameter %s is explained twice", paramsHeading, m[1])
			}
			last, d.Params[m[1]] = m[1], m[2]
		case (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) && last != "":
			d.Params[last] += " " + strings.TrimSpace(line)
		default:
			return fmt.Errorf("%s: unexpected line %q: only a list of \"- `name`: text\"", paramsHeading, line)
		}
	}
	return d.paramsFound()
}

func (d *Doc) paramsFound() error {
	if len(d.Params) == 0 {
		return errors.New(paramsHeading + " section without parameters")
	}
	return nil
}

// checkParams reports parameters of the check which the doc does not
// explain, and the other way round.
func (d *Doc) checkParams(params map[string]any) error {
	var missing, unknown []string
	for name := range params {
		if _, ok := d.Params[name]; !ok {
			missing = append(missing, name)
		}
	}
	for name := range d.Params {
		if _, ok := params[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(missing)
	slices.Sort(unknown)
	var errs []error
	if len(missing) > 0 {
		errs = append(errs, fmt.Errorf("parameters not explained in %s: %s", paramsHeading, strings.Join(missing, ", ")))
	}
	if len(unknown) > 0 {
		errs = append(errs, fmt.Errorf("%s explains parameters the check does not have: %s (have: %s)", paramsHeading,
			strings.Join(unknown, ", "), strings.Join(slices.Sorted(maps.Keys(params)), ", ")))
	}
	return errors.Join(errs...)
}

// hasFrontMatter reports whether a Markdown file looks like a check doc,
// not like a README.
func hasFrontMatter(data string) bool {
	return strings.HasPrefix(data, frontMatterDelim+"\n") || strings.HasPrefix(data, frontMatterDelim+"\r\n")
}

// Description is what the check reports, as a sentence from its doc
// ("Reports Pods which ..."); "" without a doc.
func (d *Definition) Description() string {
	if d.Doc == nil {
		return ""
	}
	return "Reports " + d.Doc.Summary + "."
}

// pagesURL is where the generated pages of the core checks are.
const pagesURL = "https://github.com/guettli/konmon/blob/%s/docs/checks/%s.md"

// PageURL is the page of a core check in the konmon repository, for the
// version of konmon (a release tag, else main); "" for other checks.
func (d *Definition) PageURL(version string) string {
	if !d.Core {
		return ""
	}
	ref := "main"
	if semverTag.MatchString(version) {
		ref = version
	}
	return fmt.Sprintf(pagesURL, ref, d.Name)
}

// semverTag is a release version, not a pseudo-version or a dirty build.
var semverTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
