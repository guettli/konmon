"use strict";

async function viewNamespaces(params) {
  const token = routing;
  const data = await api("/api/namespaces");
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "";
    const rows = data
      .filter((n) => matchesSearch([n.namespace || "cluster-scoped"], q))
      .map((n) => ({
        ...n,
        alerts:
          (n.levels.CRIT || 0) * 1e9 +
          (n.levels.UNKNOWN || 0) * 1e6 +
          (n.levels.WARN || 0) * 1e3 +
          (n.levels.GUESS || 0) * 10 +
          (n.levels.INFO || 0),
      }));
    const link = (view, params, text) => el("a", { href: hashFor(view, [], new URLSearchParams(params)) }, text);
    const columns = [
      {
        key: "namespace",
        label: "Namespace",
        value: (n) => n.namespace,
        cell: (n) =>
          el(
            "td",
            {},
            n.namespace
              ? el("a", { href: hashFor("namespace", [n.namespace], new URLSearchParams()) }, n.namespace)
              : el("span", { class: "muted" }, "cluster-scoped"),
          ),
      },
      {
        key: "alerts",
        label: "Open findings",
        value: (n) => n.alerts,
        cell: (n) =>
          el(
            "td",
            {},
            LEVELS.filter((l) => n.levels[l]).map((l, i) => [
              i ? " " : "",
              link(
                "findings",
                n.namespace ? { namespace: n.namespace, level: "all" } : { level: "all" },
                el("span", { class: `level level-${l}` }, `${n.levels[l]} ${l}`),
              ),
            ]),
          ),
      },
      {
        key: "changes",
        label: "Changes (24h)",
        value: (n) => n.changes,
        cell: (n) =>
          el(
            "td",
            { title: "Status-only changes included" },
            n.changes && n.namespace
              ? link("changes", { namespace: n.namespace, status: "1" }, String(n.changes))
              : String(n.changes),
          ),
      },
      { key: "objects", label: "Objects", value: (n) => n.objects },
    ];
    show(
      el("h1", {}, "Namespaces"),
      el(
        "div",
        { class: "controls" },
        searchBox(q, "Search namespaces", (v) => setParams({ q: v }, render)),
      ),
      el("p", { class: "count" }, `${rows.length} namespaces`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "alerts", dir: "desc" }), (key, dir) =>
        setParams({ sort: key, dir }, render),
      ),
    );
  };
  render(params);
}
