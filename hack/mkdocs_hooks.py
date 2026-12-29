"""MkDocs hook (mkdocs.yml: hooks): links from docs/ to files outside of it.

The Markdown in docs/ links to the sources with relative paths, such as
../checks/csr-pending.ts: they work on GitHub. The site has only docs/, so
those links point to the file on GitHub instead.
"""

import posixpath
import re

REPO = "https://github.com/guettli/konmon/blob/main/"
LINK = re.compile(r"\]\(([^)\s#]+)(#[^)\s]*)?\)")


def on_page_markdown(markdown, page, config, files):
    base = posixpath.dirname(page.file.src_uri)

    def rewrite(m):
        target, anchor = m.group(1), m.group(2) or ""
        if "://" in target or target.startswith(("/", "mailto:")):
            return m.group(0)
        path = posixpath.normpath(posixpath.join("docs", base, target))
        if path.startswith("docs/"):
            return m.group(0)
        return f"]({REPO}{path}{anchor})"

    return LINK.sub(rewrite, markdown)
