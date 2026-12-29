"use strict";

async function viewChanges(params) {
  const token = routing;
  const types = await resources();
  const get = (k) => params.get(k) || "";
  const since = get("since") || (get("from") ? "" : "24h");
  const qs = new URLSearchParams({ limit: "200" });
  for (const k of ["resource", "namespace", "q", "from", "until", "status", "first", "cluster"])
    if (get(k)) qs.set(k, get(k));
  if (since) qs.set("since", since);
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  let data = await api("/api/changes?" + qs);
  if (token !== routing) return;
  const rows = [...data.changes];
  const headers = ["Time", "Resource", "Namespace", "Name", "Changed fields", ""];
  const body = el("tbody", {});
  const more = el("div", {});
  const count = el("p", { class: "count" });
  const addRows = (list) => {
    for (const c of list) {
      const tr = el(
        "tr",
        { class: c.statusOnly ? "resolved" : "" },
        el(
          "td",
          { class: "nowrap", title: new Date(c.observedAt).toISOString() },
          new Date(c.observedAt).toLocaleString(),
          el("div", { class: "muted" }, ago(c.observedAt), " · ", aroundLink(c.observedAt, c.namespace)),
        ),
        el("td", { class: "wrap" }, c.resource),
        el("td", { class: "nowrap" }, c.namespace || ""),
        el(
          "td",
          { class: "wrap" },
          objectLink(c.uid, c.name),
          c.deletedAt ? el("div", { class: "muted" }, "deleted") : null,
        ),
        pathsCell(c),
        el(
          "td",
          {},
          c.first
            ? null
            : el(
                "button",
                {
                  onclick: async (e) => {
                    const next = tr.nextSibling;
                    if (next && next.classList.contains("diff-row")) {
                      next.remove();
                      return;
                    }
                    const cell = el("td", { colspan: "6" }, el("p", { class: "muted" }, "Loading…"));
                    tr.after(el("tr", { class: "diff-row" }, cell));
                    try {
                      const rev = await api(
                        `/api/objects/${encodeURIComponent(c.uid)}/revisions/${encodeURIComponent(c.resourceVersion)}`,
                      );
                      fill(
                        cell,
                        rev.diff ? diffPre(rev.diff) : el("p", { class: "muted" }, "No change besides metadata."),
                      );
                    } catch (err) {
                      fill(cell, el("p", { class: "error" }, err.message));
                    }
                  },
                },
                "diff",
              ),
        ),
      );
      // On a phone each row is a card, each cell under its column's name.
      [...tr.children].forEach((td, i) => headers[i] && (td.dataset.label = headers[i]));
      body.append(tr);
    }
  };
  const renderMore = () => {
    fill(
      count,
      `${rows.length} changes`,
      data.partial && data.next
        ? ` (stopped after reading ${data.scanned} revisions: most were filtered out; load more to go on)`
        : "",
    );
    fill(
      more,
      data.next
        ? el(
            "button",
            {
              onclick: async (e) => {
                e.target.disabled = true;
                e.target.textContent = "Loading…";
                const q2 = new URLSearchParams(qs);
                q2.set("before", data.next);
                try {
                  data = await api("/api/changes?" + q2);
                } catch (err) {
                  fill(more, el("p", { class: "error" }, err.message));
                  return;
                }
                rows.push(...data.changes);
                // More rows than a refresh would show: no auto-refresh.
                count.dataset.more = "1";
                addRows(data.changes);
                renderMore();
              },
            },
            "Load more",
          )
        : null,
    );
  };
  addRows(rows);
  renderMore();
  show(
    el("div", { class: "title-row" }, el("h1", {}, "Changes"), stableLink(params, "24h")),
    filterBox(
      el(
        "div",
        { class: "controls" },
        timeWindow(get, refetch, since, [
          ["1h", "hour"],
          ["6h", "6 hours"],
          ["24h", "day"],
          ["168h", "7 days"],
          ["720h", "30 days"],
        ]),
        el(
          "label",
          {},
          "Resource",
          select(
            "resource",
            get("resource"),
            [["", "all"], ...types.filter((t) => t.objects > 0).map((t) => [t.resource, t.resource])],
            (v) => refetch({ resource: v }),
          ),
        ),
        el(
          "label",
          {},
          "Namespace",
          namespaceInput(get("namespace"), (v) => refetch({ namespace: v })),
        ),
        searchBox(get("q"), "Search name, namespace, kind", (v) => refetch({ q: v })),
        get("namespace")
          ? el(
              "label",
              { title: "Also changes of cluster-scoped objects: Nodes, CRDs, ClusterRoles, webhooks" },
              el("input", {
                type: "checkbox",
                checked: get("cluster") === "1",
                onchange: (e) => refetch({ cluster: e.target.checked }),
              }),
              "cluster-scoped",
            )
          : null,
        el(
          "label",
          { title: "Changes of status only, e.g. heartbeats and timestamps" },
          el("input", {
            type: "checkbox",
            checked: get("status") === "1",
            onchange: (e) => refetch({ status: e.target.checked }),
          }),
          "status-only changes",
        ),
        el(
          "label",
          { title: "The first revision konmon stored of an object: not a change" },
          el("input", {
            type: "checkbox",
            checked: get("first") === "1",
            onchange: (e) => refetch({ first: e.target.checked }),
          }),
          "first revisions",
        ),
      ),
      activeFilters(params),
    ),
    count,
    el(
      "div",
      { class: "table-wrap" },
      el(
        "table",
        { class: "cards-narrow" },
        el(
          "thead",
          {},
          el(
            "tr",
            {},
            headers.map((h) => el("th", { class: "plain" }, h)),
          ),
        ),
        body,
      ),
    ),
    more,
  );
}
