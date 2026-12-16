"use strict";

async function viewEvents(params) {
  const token = routing;
  const get = (k) => params.get(k) || "";
  const qs = new URLSearchParams();
  for (const k of ["from", "until", "namespace", "initial", "ignored"]) if (get(k)) qs.set(k, get(k));
  const since = get("since") || (get("from") ? "" : "1h");
  if (since) qs.set("since", since);
  const data = await api("/api/events?" + qs);
  if (token !== routing) return;
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const kinds = {
    condition: "condition changes",
    opened: "findings opened",
    resolved: "findings resolved",
    deleted: "deletions",
    changed: "changes",
  };
  const whatLabel = {
    condition: "condition",
    opened: "opened",
    resolved: "resolved",
    deleted: "deleted",
    changed: "changed",
  };
  const render = (p) => {
    const q = p.get("q") || "";
    const minLevel = p.get("level") || "WARN";
    const hidden = new Set((p.get("hide") || "").split(",").filter(Boolean));
    const update = (u) => setParams(u, render);
    // Findings below the level are left out, like on the findings page.
    const levelOK = (e) =>
      !e.level || minLevel === "all" || LEVEL_RANK[e.level] <= Math.max(LEVEL_RANK[minLevel] ?? 3, 1);
    const rows = data.events
      .filter(
        (e) =>
          !hidden.has(e.kind) && levelOK(e) && matchesSearch([e.resource, e.namespace, e.name, e.text, e.check], q),
      )
      .map((e) => ({ ...e, _class: e.ignored ? "ignored" : "" }));
    const columns = [
      {
        key: "at",
        label: "Time",
        value: (e) => e.at,
        sortValue: (e) => Date.parse(e.at),
        cell: (e) =>
          el(
            "td",
            { class: "nowrap", title: e.at, "data-csv": new Date(e.at).toISOString() },
            new Date(e.at).toLocaleString(),
            el("div", { class: "muted" }, ago(e.at), " · ", aroundLink(e.at, e.namespace)),
          ),
      },
      {
        key: "kind",
        label: "What",
        value: (e) => e.kind,
        cell: (e) =>
          el("td", { class: "nowrap" }, e.level ? [levelSpan(e.level), " "] : null, whatLabel[e.kind] || e.kind),
      },
      {
        key: "object",
        label: "Object",
        value: (e) => `${e.namespace}/${e.name}`,
        cell: (e) =>
          el(
            "td",
            { class: "wrap" },
            objectLink(e.uid, `${e.namespace ? e.namespace + "/" : ""}${e.name}`),
            el("div", { class: "muted" }, e.resource),
          ),
      },
      {
        key: "text",
        label: "",
        value: (e) => e.text,
        cell: (e) =>
          el(
            "td",
            { class: "msg" + (e.kind === "resolved" ? " muted" : "") },
            e.text,
            e.check ? el("span", { class: "muted" }, ` [${e.check}]`) : null,
          ),
      },
    ];
    show(
      el("div", { class: "title-row" }, el("h1", {}, "Events"), stableLink(params, "1h")),
      el(
        "p",
        { class: "muted" },
        "What happened in the cluster, newest first: condition changes, findings opened and resolved, changes of objects, deletions (konmon does not store Kubernetes Events).",
      ),
      data.changesCompleteFrom
        ? el(
            "p",
            { class: "muted" },
            `The changes of objects are listed after ${new Date(data.changesCompleteFrom).toLocaleString()} only (many changes, or many of status only); the other events are complete.`,
          )
        : null,
      data.completeFrom
        ? el(
            "p",
            { class: "error" },
            `More events than shown: the list is complete only after ${new Date(data.completeFrom).toLocaleString()}. `,
            el(
              "a",
              {
                href: hashFor(
                  "events",
                  [],
                  new URLSearchParams({
                    ...(get("namespace") ? { namespace: get("namespace") } : {}),
                    from: get("from") || new Date(Date.parse(data.from)).toISOString(),
                    until: new Date(Date.parse(data.completeFrom) + 1).toISOString(),
                  }),
                ),
              },
              "The older ones",
            ),
            " or narrow the namespace.",
          )
        : null,
      el(
        "div",
        { class: "controls" },
        timeWindow(get, refetch, since, [
          ["15m", "15 minutes"],
          ["1h", "hour"],
          ["6h", "6 hours"],
          ["24h", "day"],
          ["168h", "7 days"],
        ]),
        el(
          "label",
          {},
          "Namespace",
          el("input", {
            type: "text",
            value: get("namespace"),
            placeholder: "all",
            onchange: (e) => refetch({ namespace: e.target.value.trim() }),
          }),
        ),
        searchBox(q, "Search object, text, check", (v) => update({ q: v })),
        el(
          "label",
          {},
          "Findings",
          select(
            "level",
            minLevel,
            [
              ["all", "all"],
              ["WARN", "WARN and above"],
              ["CRIT", "CRIT and UNKNOWN"],
            ],
            (v) => update({ level: v === "WARN" ? null : v }),
          ),
        ),
        el(
          "label",
          { title: "The conditions an object had when konmon first saw it: no change" },
          el("input", {
            type: "checkbox",
            checked: get("initial") === "1",
            onchange: (e) => refetch({ initial: e.target.checked }),
          }),
          "initial conditions",
        ),
        el(
          "label",
          { title: "Findings which ignore rules of --config hide" },
          el("input", {
            type: "checkbox",
            checked: get("ignored") === "1",
            onchange: (e) => refetch({ ignored: e.target.checked }),
          }),
          "ignored",
        ),
        Object.entries(kinds).map(([k, label]) =>
          el(
            "label",
            {},
            el("input", {
              type: "checkbox",
              checked: !hidden.has(k),
              onchange: (e) => {
                e.target.checked ? hidden.delete(k) : hidden.add(k);
                update({ hide: [...hidden].join(",") });
              },
            }),
            `${label} (${data.events.filter((e) => e.kind === k).length})`,
          ),
        ),
      ),
      el("p", { class: "count" }, `${rows.length} events`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "at", dir: "desc" }), (key, dir) =>
        update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}
