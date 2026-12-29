"""MkDocs hook (mkdocs.yml: hooks) for the site of the docs.

Links out of docs/: the Markdown in docs/ links to the sources with relative
paths, such as ../checks/csr-pending.ts; they work on GitHub. The site has
only docs/, so these links point to GitHub instead: files to blob/, folders
(a trailing slash) to tree/, images to the raw file. Code (fenced blocks and
code spans) is left as it is. Links with a title, <...> targets and
reference-style links are not rewritten: the strict build fails on them.
Sections included from README.md (pymdownx.snippets) are added after this
hook: they may have absolute links only.

Edit links: a generated page (do not edit) links to its source, a check page
to the doc of the check (checks/NAME.md), the CLI reference to nothing.
"""

import posixpath
import re

REPO = "https://github.com/guettli/konmon/"
LINK = re.compile(r"(!?\[(?:\\.|[^\]\\])*\])\(([^)\s#]+)(#[^)\s]*)?\)")
# Fenced code blocks and code spans, which are not rewritten.
CODE = re.compile(r"(?ms)^ *(`{3,}|~{3,}).*?^ *\1[ \t]*$|(`+).+?\2")


def outside(page, target):
    """The path in the repo of a link target outside docs/, else None."""
    if "://" in target or target.startswith(("/", "mailto:")):
        return None
    base = posixpath.dirname(page.file.src_uri)
    path = posixpath.normpath(posixpath.join("docs", base, target))
    if path == "docs" or path.startswith("docs/"):
        return None
    return path


def on_page_markdown(markdown, page, config, files):
    src = page.file.src_uri
    if src.startswith("cli/"):
        page.edit_url = None
    elif src.startswith("checks/"):
        page.edit_url = REPO + "edit/main/checks/" + posixpath.basename(src)

    def rewrite(m):
        text, target, anchor = m.group(1), m.group(2), m.group(3) or ""
        path = outside(page, target)
        if path is None:
            return m.group(0)
        if text.startswith("!"):
            return f"{text}({REPO}raw/main/{path})"
        kind = "tree" if target.endswith("/") else "blob"
        return f"{text}({REPO}{kind}/main/{path}{anchor})"

    out, last = [], 0
    for code in CODE.finditer(markdown):
        out.append(LINK.sub(rewrite, markdown[last : code.start()]))
        out.append(code.group(0))
        last = code.end()
    out.append(LINK.sub(rewrite, markdown[last:]))
    return "".join(out)
