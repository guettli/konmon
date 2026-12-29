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
    const levelOK = (e) => !e.level || levelShown(e.level, minLevel);
    const rows = data.events
      .filter(
        (e) =>
          !hidden.has(e.kind) && levelOK(e) && matchesSearch([e.resource, e.namespace, e.name, e.text, e.check], q),
      )
      .map((e) => ({ ...e, _class: e.ignored ? "ignored" : "" }));
    const grouped = p.get("group") === "1";
    const shown = grouped ? groupEvents(rows) : rows;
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
            e._events ? el("div", { class: "muted" }, `since ${new Date(e._oldest).toLocaleTimeString()}`) : null,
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
        label: "Details",
        value: (e) => e.text,
        cell: (e) =>
          e._events
            ? el(
                "td",
                { class: "msg", "data-csv": e.text },
                el(
                  "details",
                  {},
                  el("summary", {}, e.text),
                  el(
                    "ul",
                    { class: "plain" },
                    e._events.map((x) =>
                      el(
                        "li",
                        { class: x.kind === "resolved" ? "muted" : "" },
                        el("span", { class: "muted", title: x.at }, new Date(x.at).toLocaleString() + " "),
                        x.level ? [levelSpan(x.level), " "] : null,
                        // The text of a finding is its message: say opened or resolved.
                        x.kind === "opened" || x.kind === "resolved" ? `${x.kind}: ` : "",
                        x.text,
                        x.check ? el("span", { class: "muted" }, ` [${x.check}]`) : null,
                      ),
                    ),
                  ),
                ),
              )
            : el(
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
      filterBox(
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
            namespaceInput(get("namespace"), (v) => refetch({ namespace: v })),
          ),
          searchBox(q, "Search object, text, check", (v) => update({ q: v })),
          el(
            "label",
            { title: "The events of one object within a minute as one row" },
            el("input", { type: "checkbox", checked: grouped, onchange: (e) => update({ group: e.target.checked }) }),
            "by object",
          ),
          el(
            "label",
            {},
            "Findings",
            select(
              "level",
              minLevel,
              [
                ["all", "all"],
                ["WARN", "WARN, GUESS and above"],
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
        activeFilters(p),
      ),
      el("p", { class: "count" }, `${rows.length} events`, grouped ? ` in ${shown.length} rows` : ""),
      renderTable(
        columns,
        shown,
        p.get("sort") ? p : new URLSearchParams({ sort: "at", dir: "desc" }),
        (key, dir) => update({ sort: key, dir }),
        { cards: true },
      ),
    );
  };
  render(params);
}

// groupEvents: the events of one object within a minute of each other
// (also when those of other objects come between) as one row, at the
// time of the newest, with a summary like "3 condition, deleted".
function groupEvents(events) {
  const sorted = [...events].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const open = new Map();
  const groups = [];
  for (const e of sorted) {
    // Without an object: alone.
    if (!e.name) {
      groups.push({ events: [e], oldest: e.at, newest: e.at });
      continue;
    }
    // By name (a finding may lack the uid), the uid splitting re-created objects.
    const key = `${e.resource} ${e.namespace}/${e.name}`;
    const g = open.get(key);
    const at = Date.parse(e.at);
    // A gap of a minute at most, a group of 10 minutes at most.
    if (
      g &&
      (!g.uid || !e.uid || g.uid === e.uid) &&
      Date.parse(g.oldest) - at <= 60000 &&
      Date.parse(g.newest) - at <= 600000
    ) {
      g.events.push(e);
      g.oldest = e.at;
      g.uid ||= e.uid;
    } else {
      const n = { events: [e], oldest: e.at, newest: e.at, uid: e.uid };
      open.set(key, n);
      groups.push(n);
    }
  }
  return groups.map(({ events: list, oldest }) => {
    const first = list[0];
    if (list.length === 1) return first;
    const counts = new Map();
    for (const e of list) counts.set(e.kind, (counts.get(e.kind) || 0) + 1);
    // Findings first, deletion last: "finding opened, 4 condition changes, deleted".
    const words = {
      opened: ["finding opened", "findings opened"],
      resolved: ["finding resolved", "findings resolved"],
      condition: ["condition change", "condition changes"],
      changed: ["change", "changes"],
      deleted: ["deleted", "deleted"],
    };
    const text = Object.keys(words)
      .concat([...counts.keys()].filter((k) => !words[k]))
      .filter((k) => counts.has(k))
      .map((k) => {
        const n = counts.get(k);
        const [one, many] = words[k] || [k, k];
        return n === 1 ? one : k === "deleted" ? one : `${n} ${many}`;
      })
      .join(", ");
    const worst = list.filter((e) => e.level).sort((a, b) => LEVEL_RANK[a.level] - LEVEL_RANK[b.level])[0];
    return {
      ...first,
      kind: `${list.length} events`,
      level: worst?.level,
      text,
      check: "",
      uid: first.uid || list.find((e) => e.uid)?.uid,
      _events: list,
      _oldest: oldest,
      _class: list.every((e) => e.ignored) ? "ignored" : "",
    };
  });
}
