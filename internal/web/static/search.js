"use strict";

// snippetEl: a search hit's text around the match, the match marked
// (built as text, never as HTML).
function snippetEl(s) {
  return el(
    "div",
    { class: "snippet" },
    s.path ? el("div", { class: "muted mono" }, s.path) : null,
    el("span", { class: "mono" }, s.pre, s.match ? el("mark", {}, s.match) : null, s.post),
  );
}

// searchAbort: the running search; a new one (or leaving the page) stops
// it on the server.
let searchAbort = null;

// viewSearch: the full-text search over what konmon stored: objects (also
// deleted ones), findings (also resolved ones) and condition changes.
async function viewSearch(params) {
  const token = routing;
  const q = params.get("q") || "",
    ns = params.get("namespace") || "",
    kind = params.get("kind") || "";
  // A new search is a new history entry: Back returns to the one before.
  const go = (u) => {
    const p = new URLSearchParams(params);
    for (const [k, v] of Object.entries(u)) v ? p.set(k, v) : p.delete(k);
    const hash = hashFor("search", [], p);
    // The same search again (data changed meanwhile): no hashchange.
    if (location.hash === hash) route();
    else location.hash = hash;
  };
  const input = el("input", {
    type: "search",
    value: q,
    placeholder: 'words (all must match), "a phrase"',
    "aria-label": "Search",
    onkeydown: (e) => e.key === "Enter" && go({ q: e.target.value.trim() }),
  });
  const kindInput = el("input", {
    type: "text",
    value: kind,
    placeholder: "all",
    "aria-label": "Kind",
    size: 12,
    onchange: (e) => go({ kind: e.target.value.trim() }),
  });
  const head = [
    el("h1", {}, "Search"),
    el(
      "p",
      { class: "muted" },
      "Everything konmon stored: the objects as they are now (also deleted ones, Secrets without their data), the findings (also resolved ones) and the condition changes. Case-insensitive, every word must match.",
    ),
    el(
      "div",
      { class: "controls" },
      input,
      el("button", { type: "button", onclick: () => go({ q: input.value.trim() }) }, "Search"),
      el(
        "label",
        {},
        "Namespace",
        namespaceInput(ns, (v) => go({ namespace: v })),
      ),
      el("label", {}, "Kind", kindInput),
    ),
  ];
  // Like the server: a word of 3 characters at least.
  if (!q.split(/[\s"]+/).some((w) => [...w].length >= 3)) {
    show(...head, el("p", { class: "muted" }, "Type a word of at least 3 characters and press Enter."));
    requestAnimationFrame(() => input.focus());
    return;
  }
  show(...head, el("p", { class: "muted" }, "Searching…"));
  searchAbort?.abort();
  const abort = (searchAbort = new AbortController());
  window.addEventListener("hashchange", () => abort.abort(), { once: true });
  let r;
  try {
    r = await api("/api/search?" + new URLSearchParams({ q, namespace: ns, kind, limit: "100" }), abort.signal);
  } catch (e) {
    if (e.name === "AbortError") return;
    throw e;
  }
  if (token !== routing) return;
  const more = (g) => (r.truncated?.includes(g) ? " (the first 100: narrow the search)" : "");
  const objectName = (x) =>
    el(
      "td",
      { class: "wrap" },
      x.uid && x.name ? objectLink(x.uid, x.name) : x.name || x.uid,
      x.deletedAt ? el("span", { class: "muted" }, " (deleted)") : null,
    );
  show(
    ...head,
    el(
      "p",
      { class: "count" },
      `${r.objects.length} objects, ${r.findings.length} findings, ${r.conditions.length} condition changes (${r.tookMs} ms)`,
    ),
    el("h2", {}, `Objects (${r.objects.length})${more("objects")}`),
    r.objects.length
      ? localTable(
          [
            { key: "kind", label: "Kind", value: (x) => x.kind, cls: "nowrap" },
            {
              key: "namespace",
              label: "Namespace",
              value: (x) => x.namespace || "",
              cell: (x) => namespaceCell(x.namespace),
            },
            { key: "name", label: "Name", value: (x) => x.name, cell: objectName },
            {
              key: "match",
              label: "Match",
              value: (x) => x.snippet.path,
              cell: (x) => el("td", { class: "msg" }, snippetEl(x.snippet)),
            },
          ],
          r.objects,
          "",
        )
      : el("p", { class: "muted" }, "No object."),
    el("h2", {}, `Findings (${r.findings.length})${more("findings")}`),
    r.findings.length
      ? localTable(
          [
            {
              key: "level",
              label: "Level",
              value: (f) => f.level,
              sortValue: (f) => LEVEL_RANK[f.level],
              cell: (f) => el("td", {}, levelSpan(f.level)),
            },
            {
              key: "check",
              label: "Check",
              value: (f) => f.check,
              cell: (f) =>
                el(
                  "td",
                  { class: "nowrap" },
                  f.check,
                  f.ignored ? el("div", { class: "muted", title: f.ignored }, "ignored") : null,
                ),
            },
            { key: "name", label: "Object", value: (f) => f.name, cell: objectName },
            {
              key: "message",
              label: "Match",
              value: (f) => f.message,
              cell: (f) => el("td", { class: "msg", "data-csv": f.message }, snippetEl(f.snippet)),
            },
            {
              key: "resolved",
              label: "Open",
              value: (f) => f.resolved || "open",
              cell: (f) =>
                f.resolved
                  ? el("td", { class: "muted nowrap", title: f.resolved }, `resolved ${ago(f.resolved)}`)
                  : el("td", { class: "nowrap", title: f.firstSeen }, `since ${ago(f.firstSeen).replace(" ago", "")}`),
            },
          ],
          r.findings,
          "",
        )
      : el("p", { class: "muted" }, "No finding."),
    el("h2", {}, `Condition changes (${r.conditions.length})${more("conditions")}`),
    r.conditions.length
      ? localTable(
          [
            { key: "at", label: "When", value: (c) => c.at, cell: (c) => timeCell(c.at) },
            { key: "kind", label: "Kind", value: (c) => c.kind || "", cls: "nowrap" },
            { key: "name", label: "Object", value: (c) => c.name || "", cell: objectName },
            {
              key: "type",
              label: "Condition",
              value: (c) => c.type,
              cell: (c) =>
                el("td", { class: "nowrap" }, c.change === "removed" ? `${c.type} removed` : `${c.type}=${c.status}`),
            },
            {
              key: "match",
              label: "Match",
              value: (c) => c.reason || "",
              cell: (c) => el("td", { class: "msg" }, snippetEl(c.snippet)),
            },
          ],
          r.conditions,
          "at",
          "desc",
        )
      : el("p", { class: "muted" }, "No condition change."),
  );
}
