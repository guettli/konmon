// konmon web UI: plain JavaScript, no build step. All data is inserted as
// text (never as HTML), so object content cannot inject markup.
"use strict";

const LEVELS = ["CRIT", "UNKNOWN", "WARN", "INFO"];
const LEVEL_RANK = { CRIT: 0, UNKNOWN: 1, WARN: 2, INFO: 3 };

// el creates an element: el("a", {href: "#"}, "text", child, ...).
function el(tag, attrs, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (k === "value") e.value = v;
    else if (k === "checked") e.checked = !!v;
    else e.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat(Infinity)) {
    if (c === undefined || c === null || c === false) continue;
    e.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return e;
}

async function api(path, signal) {
  const r = await fetch(path, { headers: { Accept: "application/json" }, signal });
  if (!r.ok) throw new Error(`${path}: ${r.status} ${(await r.text()).trim()}`);
  return r.json();
}

// --- routing: #/view/arg?param=value ---

function parseHash() {
  const h = location.hash.replace(/^#\/?/, "");
  const [path, query] = h.split("?");
  const parts = path.split("/").filter(Boolean).map(decodeURIComponent);
  return { view: parts[0] || "overview", args: parts.slice(1), params: new URLSearchParams(query || "") };
}

function hashFor(view, args, params) {
  let h = "#/" + [view, ...args.map(encodeURIComponent)].join("/");
  const q = params.toString();
  return q ? h + "?" + q : h;
}

// setParam changes URL parameters of the current view without a new
// history entry, and calls rerender.
function setParams(updates, rerender) {
  const r = parseHash();
  for (const [k, v] of Object.entries(updates)) {
    if (v === "" || v === null || v === undefined || v === false) r.params.delete(k);
    else r.params.set(k, v === true ? "1" : v);
  }
  history.replaceState(null, "", hashFor(r.view, r.args, r.params));
  // A namespace chosen on the page is the scope now.
  if ("namespace" in updates) updateScope(r.view, r.params);
  rerender(r.params);
}

// --- formatting ---

function ago(t, now) {
  if (!t) return "";
  const s = Math.round(((now ? new Date(now) : new Date()) - new Date(t)) / 1000);
  const abs = Math.abs(s);
  let v;
  if (abs < 60) v = `${abs}s`;
  else if (abs < 3600) v = `${Math.floor(abs / 60)}m`;
  else if (abs < 86400)
    v = `${Math.floor(abs / 3600)}h${Math.floor((abs % 3600) / 60) ? Math.floor((abs % 3600) / 60) + "m" : ""}`;
  else
    v = `${Math.floor(abs / 86400)}d${Math.floor((abs % 86400) / 3600) ? Math.floor((abs % 86400) / 3600) + "h" : ""}`;
  return s >= 0 ? `${v} ago` : `in ${v}`;
}

function timeCell(t, now) {
  if (!t) return el("td", { class: "nowrap" });
  return el("td", { class: "nowrap", title: new Date(t).toISOString() }, ago(t, now));
}

function levelSpan(level) {
  return el("span", { class: `level level-${level}` }, level);
}

function objectLink(uid, text) {
  return uid ? el("a", { href: hashFor("object", [uid], new URLSearchParams()) }, text) : text;
}

// --- tables ---

// renderTable returns a table of rows. columns: {key, label, value(row)
// for sorting and search, cell(row) -> td (optional), cls}. The sort is
// kept in params (sort, dir); onSort(key, dir) is called on a click.
function renderTable(columns, rows, params, onSort) {
  const sortKey = params.get("sort") || "";
  const dir = params.get("dir") === "desc" ? -1 : 1;
  const col = columns.find((c) => c.key === sortKey);
  if (col) {
    const v = col.sortValue || col.value;
    rows = [...rows].sort((a, b) => {
      const x = v(a),
        y = v(b);
      if (x === y) return 0;
      if (x === undefined || x === null || x === "") return 1;
      if (y === undefined || y === null || y === "") return -1;
      return (x < y ? -1 : 1) * dir;
    });
  }
  const head = el(
    "tr",
    {},
    columns.map((c) =>
      el(
        "th",
        {
          class: c.key === sortKey ? (dir < 0 ? "sorted-desc" : "sorted-asc") : "",
          title: "Sort",
          onclick: () => onSort(c.key, c.key === sortKey && dir > 0 ? "desc" : "asc"),
        },
        c.label,
      ),
    ),
  );
  const body = el("tbody", {});
  const max = 2000;
  for (const r of rows.slice(0, max)) {
    const tr = el("tr", { class: r._class || "" });
    for (const c of columns) tr.append(c.cell ? c.cell(r) : el("td", { class: c.cls || "" }, c.value(r) ?? ""));
    body.append(tr);
  }
  const table = el("div", { class: "table-wrap" }, el("table", {}, el("thead", {}, head), body));
  if (rows.length > max)
    table.append(el("p", { class: "muted" }, `Showing ${max} of ${rows.length} rows: filter to see the others.`));
  return table;
}

// checkSummary is one row per check of the findings: how many of each
// level, in how many namespaces; a click shows the findings of the check.
function checkSummary(findings, pick) {
  const byCheck = new Map();
  for (const f of findings) {
    const c = byCheck.get(f.check) || { check: f.check, total: 0, levels: {}, namespaces: new Set(), worst: 9 };
    c.total++;
    c.levels[f.level] = (c.levels[f.level] || 0) + 1;
    if (f.namespace) c.namespaces.add(f.namespace);
    c.worst = Math.min(c.worst, LEVEL_RANK[f.level]);
    byCheck.set(f.check, c);
  }
  return localTable(
    [
      {
        key: "worst",
        label: "Worst",
        value: (c) => c.worst,
        cell: (c) => el("td", {}, levelSpan(LEVELS[c.worst] || "INFO")),
      },
      {
        key: "check",
        label: "Check",
        value: (c) => c.check,
        cell: (c) =>
          el(
            "td",
            {},
            el(
              "a",
              {
                href: "#",
                onclick: (e) => {
                  e.preventDefault();
                  pick(c.check);
                },
              },
              c.check,
            ),
          ),
      },
      {
        key: "total",
        label: "Findings",
        value: (c) => c.total,
        cell: (c) =>
          el(
            "td",
            {},
            String(c.total),
            " ",
            LEVELS.filter((l) => c.levels[l]).map((l) => el("span", { class: `level-${l}` }, ` ${c.levels[l]} ${l}`)),
          ),
      },
      { key: "namespaces", label: "Namespaces", value: (c) => c.namespaces.size },
    ],
    [...byCheck.values()],
    "worst",
  );
}

// localTable is a table which keeps its sort itself (not in the URL), for
// tables on a page with others.
function localTable(columns, rows, sort, dir) {
  const box = el("div", {});
  const p = new URLSearchParams({ sort: sort || "", dir: dir || "asc" });
  const render = () =>
    fill(
      box,
      renderTable(columns, rows, p, (key, d) => {
        p.set("sort", key);
        p.set("dir", d);
        render();
      }),
    );
  render();
  return box;
}

// matchesSearch: every word of q is in one of the values (case-insensitive).
function matchesSearch(values, q) {
  if (!q) return true;
  const text = values.join("\u0000").toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => text.includes(w));
}

function select(name, value, options, onchange) {
  // A value from the URL which is not an option is shown as one.
  if (value && !options.some(([v]) => v === value)) options = [...options, [value, value]];
  return el(
    "select",
    { name, onchange: (e) => onchange(e.target.value) },
    options.map(([v, label]) => el("option", { value: v, selected: v === value }, label)),
  );
}

function facetOptions(rows, get, allLabel) {
  const counts = new Map();
  for (const r of rows) {
    const v = get(r);
    if (v) counts.set(v, (counts.get(v) || 0) + 1);
  }
  return [["", allLabel], ...[...counts.keys()].sort().map((v) => [v, `${v} (${counts.get(v)})`])];
}

// ruleLink shows ignore rules for a finding on a click: from narrow to
// wide, with the open findings each would hide, to copy into --config.
function ruleLink(f) {
  const box = el("div", {});
  const link = el(
    "a",
    { href: "#", title: "Ignore rules which would hide this finding, for the config file" },
    "ignore rule…",
  );
  let loading = null,
    open = false;
  link.addEventListener("click", async (e) => {
    e.preventDefault();
    open = !open;
    if (!open) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    if (loading) return;
    fill(box, el("p", { class: "muted" }, "Loading…"));
    loading = api(`/api/findings/${f.id}/rules`);
    try {
      const rules = await loading;
      fill(
        box,
        el(
          "p",
          { class: "muted" },
          "Add one to the list under ignore: in the config file (--config), and say why in comment:",
        ),
        el(
          "div",
          { class: "rules" },
          rules.map((r) =>
            el(
              "details",
              {},
              el("summary", {}, `${r.label}: hides ${r.matches} open finding${r.matches === 1 ? "" : "s"}`),
              el("pre", {}, r.yaml),
              el(
                "button",
                {
                  onclick: async (ev) => {
                    try {
                      await navigator.clipboard.writeText(r.yaml);
                      ev.target.textContent = "copied";
                    } catch {
                      window.prompt("Copy the rule:", r.yaml);
                    }
                  },
                },
                "copy",
              ),
            ),
          ),
        ),
      );
    } catch (err) {
      loading = null;
      fill(box, el("p", { class: "error" }, err.message));
    }
  });
  return [link, box];
}

function searchBox(value, placeholder, onchange) {
  let timer;
  return el("input", {
    type: "search",
    value,
    placeholder,
    oninput: (e) => {
      clearTimeout(timer);
      timer = setTimeout(() => onchange(e.target.value), 200);
    },
  });
}

// --- views ---

const main = () => document.getElementById("main");

// fill replaces the children of node, skipping null, undefined and false.
function fill(node, ...children) {
  node.replaceChildren(...children.flat(Infinity).filter((n) => n !== null && n !== undefined && n !== false));
}

function show(...nodes) {
  fill(main(), ...nodes);
  // Each page its title: several open tabs are told apart.
  const h1 = main().querySelector("h1");
  document.title = h1 ? `${h1.textContent} · konmon` : "konmon";
}

// localInput formats a time for an input of type datetime-local.
function localInput(t) {
  const d = new Date(t);
  const pad = (n) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

async function viewFindings(params) {
  const since = params.get("since") || "";
  const at = params.get("at") || "";
  const token = routing;
  const qs = new URLSearchParams();
  if (at) qs.set("at", at);
  else if (since) qs.set("since", since);
  const data = await api("/api/findings" + (qs.toString() ? "?" + qs : ""));
  const all = data.findings.map((f) => ({
    ...f,
    // Resolved after the time shown: it was open then.
    _class: [f.resolved && !at ? "resolved" : "", f.ignored ? "ignored" : ""].join(" "),
  }));
  const showValue = at ? "at" : since;
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const render = (p) => {
    const minLevel = p.get("level") || "WARN";
    const q = p.get("q") || "";
    const check = p.get("check") || "",
      ns = p.get("namespace") || "",
      res = p.get("resource") || "";
    const showIgnored = p.get("ignored") === "1";
    // new: only findings first seen within this duration before now (or
    // the time shown).
    const newWithin = { "1h": 3600000, "24h": 86400000, "168h": 7 * 86400000 }[p.get("new")] || 0;
    const ref = Date.parse(data.at || data.now);
    const byCheck = p.get("group") === "check";
    let hidden = 0;
    const rows = all.filter((f) => {
      if (!showIgnored && f.ignored) return false;
      if (newWithin && ref - Date.parse(f.firstSeen) > newWithin) return false;
      if (check && f.check !== check) return false;
      if (ns && f.namespace !== ns) return false;
      if (res && f.resource !== res) return false;
      if (
        !matchesSearch(
          [f.level, f.check, f.namespace, f.resource, f.kind, f.name, f.message, f.container, f.condition, f.key],
          q,
        )
      )
        return false;
      // CRIT also shows UNKNOWN: a condition which is not known may be critical.
      if (minLevel !== "all" && LEVEL_RANK[f.level] > Math.max(LEVEL_RANK[minLevel] ?? 3, 1)) {
        hidden++;
        return false;
      }
      return true;
    });
    const update = (u) => setParams(u, render);
    // The filter lists count what the level and ignored filters leave.
    const shownLevels = all.filter(
      (f) =>
        (showIgnored || !f.ignored) &&
        (!newWithin || ref - Date.parse(f.firstSeen) <= newWithin) &&
        (minLevel === "all" || LEVEL_RANK[f.level] <= Math.max(LEVEL_RANK[minLevel] ?? 3, 1)),
    );
    const columns = [
      {
        key: "level",
        label: "Level",
        value: (f) => f.level,
        sortValue: (f) => LEVEL_RANK[f.level],
        cell: (f) => el("td", {}, levelSpan(f.level)),
      },
      { key: "check", label: "Check", value: (f) => f.check, cls: "nowrap" },
      { key: "namespace", label: "Namespace", value: (f) => f.namespace, cls: "nowrap" },
      { key: "resource", label: "Resource", value: (f) => f.resource, cls: "wrap" },
      {
        key: "name",
        label: "Name",
        value: (f) => f.name,
        cell: (f) => el("td", { class: "wrap" }, objectLink(f.uid, f.name)),
      },
      {
        key: "message",
        label: "Message",
        value: (f) => f.message,
        cell: (f) =>
          el(
            "td",
            { class: "msg" },
            f.message,
            f.group ? el("div", { class: "muted" }, f.group) : null,
            f.ignored ? el("div", { class: "muted" }, "ignored: " + f.ignored) : null,
            el("div", { class: "small" }, changesBefore(f), f.resolved ? null : [" · ", ruleLink(f)]),
          ),
      },
      {
        key: "firstSeen",
        label: "First seen",
        value: (f) => f.firstSeen,
        cell: (f) => timeCell(f.firstSeen, data.now),
      },
      {
        key: "resolved",
        label: "Resolved",
        value: (f) => f.resolved || "",
        cell: (f) => timeCell(f.resolved, data.now),
      },
      {
        key: "opened7d",
        label: "Opened (7d)",
        value: (f) => f.opened7d || 0,
        cell: (f) =>
          el(
            "td",
            {
              class: (f.opened7d || 0) >= 3 ? "level-WARN" : "",
              title:
                (f.opened7d || 0) >= 3
                  ? "It comes and goes (flaps): a candidate for an ignore rule or a longer forSeconds"
                  : "How often it was opened in the 7 days before",
            },
            String(f.opened7d || 0),
          ),
      },
    ];
    const controls = el(
      "div",
      { class: "controls" },
      el(
        "label",
        {},
        "Show",
        select(
          "since",
          showValue,
          [
            ["", "open now"],
            ["24h", "open or resolved in 24h"],
            ["168h", "… in 7 days"],
            ["720h", "… in 30 days"],
            ["at", "open at a time…"],
          ],
          (v) =>
            refetch(
              v === "at" ? { since: null, at: new Date(Date.now() - 3600000).toISOString() } : { since: v, at: null },
            ),
        ),
      ),
      at
        ? el(
            "form",
            {
              class: "inline",
              onsubmit: (e) => {
                e.preventDefault();
                const v = e.target.elements.at.value;
                if (v) refetch({ at: new Date(v).toISOString() });
              },
            },
            el("input", {
              type: "datetime-local",
              name: "at",
              value: localInput(data.at),
              title: "Local time",
              max: localInput(data.now),
            }),
            el("button", { type: "submit" }, "Show"),
          )
        : null,
      el(
        "label",
        {},
        "Level",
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
        {},
        "Check",
        select(
          "check",
          check,
          facetOptions(shownLevels, (f) => f.check, "all"),
          (v) => update({ check: v }),
        ),
      ),
      el(
        "label",
        {},
        "Namespace",
        select(
          "namespace",
          ns,
          facetOptions(shownLevels, (f) => f.namespace, "all"),
          (v) => update({ namespace: v }),
        ),
      ),
      el(
        "label",
        {},
        "Resource",
        select(
          "resource",
          res,
          facetOptions(shownLevels, (f) => f.resource, "all"),
          (v) => update({ resource: v }),
        ),
      ),
      searchBox(q, "Search findings", (v) => update({ q: v })),
      all.some((f) => f.ignored)
        ? el(
            "label",
            {},
            el("input", {
              type: "checkbox",
              checked: showIgnored,
              onchange: (e) => update({ ignored: e.target.checked }),
            }),
            "ignored",
          )
        : null,
      el(
        "label",
        { title: "One row per check, with the number of findings per level" },
        el("input", {
          type: "checkbox",
          checked: byCheck,
          onchange: (e) => update({ group: e.target.checked ? "check" : null }),
        }),
        "by check",
      ),
      el(
        "label",
        { title: "Only findings first seen recently: what is new" },
        "First seen",
        select(
          "new",
          p.get("new") || "",
          [
            ["", "any time"],
            ["1h", "in the last hour"],
            ["24h", "in the last day"],
            ["168h", "in the last 7 days"],
          ],
          (v) => update({ new: v }),
        ),
      ),
      el("button", { onclick: () => route() }, "Reload"),
    );
    const counts = LEVELS.map((l) => [l, rows.filter((f) => f.level === l).length]).filter(([, n]) => n > 0);
    show(
      el(
        "h1",
        {},
        at ? `Findings open at ${new Date(data.at).toLocaleString()}` : since ? "Findings" : "Open findings",
      ),
      at && data.oldest && new Date(data.at) < new Date(data.oldest)
        ? el(
            "p",
            { class: "error" },
            `konmon has no data before ${new Date(data.oldest).toLocaleString()}: nothing is known about this time.`,
          )
        : null,
      controls,
      el(
        "p",
        { class: "count" },
        `${rows.length} findings`,
        counts.length ? " (" : "",
        counts.map(([l, n], i) => [i ? ", " : "", el("span", { class: `level-${l}` }, `${n} ${l}`)]),
        counts.length ? ")" : "",
        hidden ? `, ${hidden} below the level` : "",
      ),
      byCheck
        ? checkSummary(rows, (check) => update({ check, group: null }))
        : renderTable(columns, rows, p, (key, dir) => update({ sort: key, dir })),
    );
  };
  if (token === routing) render(params);
}

let resourcesCache,
  resourcesAt = 0;
async function resources() {
  if (!resourcesCache || Date.now() - resourcesAt > 60000) {
    resourcesCache = await api("/api/resources");
    resourcesAt = Date.now();
  }
  return resourcesCache;
}

let objectsAbort;

async function viewObjects(params) {
  const token = routing;
  const types = await resources();
  const resource = params.get("resource") || "",
    ns = params.get("namespace") || "",
    q = params.get("q") || "";
  const labelSel = params.get("labels") || "",
    contains = params.get("contains") || "";
  const deleted = params.get("deleted") === "1";
  const qs = new URLSearchParams({ limit: "2000" });
  // The server sorts, so a sort covers all objects, not only those shown.
  const serverSort = {
    resource: "resource",
    namespace: "namespace",
    name: "name",
    firstSeen: "first_seen",
    updatedAt: "updated_at",
    deletedAt: "deleted_at",
  };
  if (serverSort[params.get("sort")]) {
    qs.set("sort", serverSort[params.get("sort")]);
    if (params.get("dir") === "desc") qs.set("dir", "desc");
  }
  if (resource) qs.set("resource", resource);
  if (ns) qs.set("namespace", ns);
  if (q) qs.set("q", q);
  if (labelSel) qs.set("labels", labelSel);
  if (contains) qs.set("contains", contains);
  if (deleted) qs.set("deleted", "1");
  // A search with labels or contains reads every object: a new one
  // cancels the one before.
  objectsAbort?.abort();
  objectsAbort = new AbortController();
  let data,
    error = null;
  try {
    data = await api("/api/objects?" + qs, objectsAbort.signal);
  } catch (err) {
    if (err.name === "AbortError") return;
    // Keep the controls, to fix a bad selector.
    data = { objects: [], total: 0 };
    error = err.message;
  }
  if (token !== routing) return;
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const render = (p) => {
    const columns = [
      { key: "resource", label: "Resource", value: (o) => o.resource, cls: "nowrap" },
      { key: "namespace", label: "Namespace", value: (o) => o.namespace, cls: "nowrap" },
      { key: "name", label: "Name", value: (o) => o.name, cell: (o) => el("td", {}, objectLink(o.uid, o.name)) },
      { key: "firstSeen", label: "First seen", value: (o) => o.firstSeen, cell: (o) => timeCell(o.firstSeen) },
      { key: "updatedAt", label: "Changed", value: (o) => o.updatedAt, cell: (o) => timeCell(o.updatedAt) },
      { key: "deletedAt", label: "Deleted", value: (o) => o.deletedAt || "", cell: (o) => timeCell(o.deletedAt) },
    ];
    const rows = data.objects.map((o) => ({ ...o, _class: o.deletedAt ? "resolved" : "" }));
    show(
      el("h1", {}, "Objects"),
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Type",
          select(
            "resource",
            resource,
            [
              ["", "all"],
              ...types.filter((t) => t.objects > 0 || deleted).map((t) => [t.resource, `${t.resource} (${t.objects})`]),
            ],
            (v) => refetch({ resource: v }),
          ),
        ),
        el(
          "label",
          {},
          "Namespace",
          el("input", {
            type: "text",
            value: ns,
            placeholder: "all",
            onchange: (e) => refetch({ namespace: e.target.value.trim() }),
          }),
        ),
        searchBox(q, "Search name, namespace, kind", (v) => refetch({ q: v })),
        el(
          "label",
          { title: "A label selector: app=web,tier!=db,env in (a,b),!canary" },
          "Labels",
          el("input", {
            type: "text",
            value: labelSel,
            placeholder: "app=web,tier!=db",
            onchange: (e) => refetch({ labels: e.target.value.trim() }),
          }),
        ),
        el(
          "label",
          {
            title:
              "Text anywhere in the stored object (case-sensitive): a ConfigMap name, an image, an IP. Reads every object: give a type or namespace on big databases.",
          },
          "Contains",
          el("input", {
            type: "text",
            value: contains,
            placeholder: "text in the object",
            onchange: (e) => refetch({ contains: e.target.value }),
          }),
        ),
        el(
          "label",
          {},
          el("input", { type: "checkbox", checked: deleted, onchange: (e) => refetch({ deleted: e.target.checked }) }),
          "deleted",
        ),
      ),
      error ? el("p", { class: "error" }, error) : null,
      el(
        "p",
        { class: "count" },
        data.totalCapped
          ? `${data.objects.length} of more than ${data.total - 1} objects`
          : data.total > data.objects.length
            ? `${data.objects.length} of ${data.total} objects: narrow the type, namespace or search to see the others`
            : `${data.total} objects`,
      ),
      renderTable(columns, rows, p, (key, dir) => refetch({ sort: key, dir })),
    );
  };
  render(params);
}

// timeWindow is the time control of Events and Changes: a preset ("the
// last hour") or a window from/until in local time.
function timeWindow(get, refetch, since, presets) {
  const from = get("from"),
    until = get("until");
  const custom = !!from;
  const sel = select("window", custom ? "custom" : since, [...presets, ["custom", "a time window…"]], (v) => {
    if (v !== "custom") refetch({ since: v, from: null, until: null });
    else {
      // The window of the preset shown, to adjust.
      const units = { m: 60000, h: 3600000 };
      const m = /^(\d+)([mh])$/.exec(since || "1h");
      const end = Date.now();
      const span = m ? Number(m[1]) * units[m[2]] : 3600000;
      refetch({ since: null, from: new Date(end - span).toISOString(), until: new Date(end).toISOString() });
    }
  });
  if (!custom) return el("label", {}, "Last", sel);
  return el(
    "form",
    {
      class: "inline",
      onsubmit: (e) => {
        e.preventDefault();
        const f = e.target.elements.from.value,
          u = e.target.elements.until.value;
        if (f) refetch({ from: new Date(f).toISOString(), until: u ? new Date(u).toISOString() : null });
      },
    },
    sel,
    el("label", {}, "From", el("input", { type: "datetime-local", name: "from", value: localInput(from) })),
    el(
      "label",
      {},
      "until",
      el("input", {
        type: "datetime-local",
        name: "until",
        value: until ? localInput(until) : "",
        title: "Empty: now",
      }),
    ),
    el("button", { type: "submit" }, "Show"),
  );
}

// aroundLink links to the events of a namespace 15 minutes around a time.
function aroundLink(at, namespace) {
  const t = Date.parse(at);
  const p = new URLSearchParams({
    from: new Date(t - 15 * 60000).toISOString(),
    until: new Date(t + 15 * 60000).toISOString(),
  });
  if (namespace) p.set("namespace", namespace);
  return el(
    "a",
    { href: hashFor("events", [], p), title: "The events of the namespace 15 minutes before and after" },
    "±15 min",
  );
}

// changesBefore links to the changes in the namespace of a finding (all
// namespaces for a cluster-scoped object) in the 30 minutes before it was
// first seen.
function changesBefore(f) {
  const t = new Date(f.firstSeen).getTime();
  const p = new URLSearchParams({
    from: new Date(t - 30 * 60000).toISOString(),
    until: new Date(t + 60000).toISOString(),
    status: "1",
    first: "1",
  });
  if (f.namespace) {
    p.set("namespace", f.namespace);
    p.set("cluster", "1");
  }
  const events = new URLSearchParams({ from: p.get("from"), until: p.get("until") });
  if (f.namespace) events.set("namespace", f.namespace);
  return [
    el(
      "a",
      {
        href: hashFor("changes", [], p),
        title:
          "What changed in the 30 minutes before this finding was first seen: in its namespace and of cluster-scoped objects",
      },
      "changes before",
    ),
    " · ",
    el(
      "a",
      {
        href: hashFor("events", [], events),
        title: "Condition changes, findings and deletions in the 30 minutes before this finding was first seen",
      },
      "events before",
    ),
  ];
}

function pathsCell(c) {
  if (c.first) return el("td", { class: "muted" }, "first stored revision");
  if (c.previousPruned) return el("td", { class: "muted" }, "the revision before is pruned (--retention)");
  if (!c.paths || c.paths.length === 0) return el("td", { class: "muted" }, "metadata only");
  const shown = c.paths.slice(0, 4);
  return el(
    "td",
    { class: "msg mono", title: c.paths.join("\n") },
    shown.join(", "),
    c.paths.length > 4 ? ` +${c.paths.length - 4}` : "",
  );
}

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
    el("h1", {}, "Changes"),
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
        "Type",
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
        el("input", {
          type: "text",
          value: get("namespace"),
          placeholder: "all",
          onchange: (e) => refetch({ namespace: e.target.value.trim() }),
        }),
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
    count,
    el(
      "div",
      { class: "table-wrap" },
      el(
        "table",
        {},
        el(
          "thead",
          {},
          el(
            "tr",
            {},
            ["Time", "Resource", "Namespace", "Name", "Changed fields", ""].map((h) => el("th", { class: "plain" }, h)),
          ),
        ),
        body,
      ),
    ),
    more,
  );
}

function cores(v) {
  if (v === undefined || v === null || v < 0) return "";
  return v >= 1 ? `${+v.toFixed(2)}` : `${Math.round(v * 1000)}m`;
}

function bytes(v) {
  if (v === undefined || v === null || v < 0) return "";
  const gi = v / 2 ** 30;
  return gi >= 1 ? `${+gi.toFixed(1)}Gi` : `${Math.ceil(v / 2 ** 20)}Mi`;
}

// savings: what the suggestion frees (positive) or adds (negative) for all
// replicas; undefined without a request or a suggestion.
function savings(c, req, sug) {
  if (!c.enough || req < 0 || sug < 0) return undefined;
  return (req - sug) * c.replicas;
}

async function viewResources(params) {
  const token = routing;
  const since = params.get("since") || "168h",
    minHours = params.get("minHours") || "24";
  const data = await api(`/api/usage?since=${encodeURIComponent(since)}&minHours=${encodeURIComponent(minHours)}`);
  if (token !== routing) return;
  const all = data.containers.map((c) => ({
    ...c,
    cpuSave: savings(c, c.cpuRequestCores, c.suggestCpuCores),
    memSave: savings(c, c.memoryRequestBytes, c.suggestMemoryBytes),
    _class: c.enough ? "" : "resolved",
  }));
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const render = (p) => {
    const ns = p.get("namespace") || "",
      q = p.get("q") || "";
    const update = (u) => setParams(u, render);
    // Per namespace, for all Pods: requested, used and freed, each only
    // over containers which run all the time (no Jobs, no init containers)
    // and have a request of that resource.
    const byNs = new Map();
    for (const c of all) {
      const n = byNs.get(c.namespace) || {
        namespace: c.namespace,
        containers: 0,
        cpuReq: 0,
        cpuUse: 0,
        memReq: 0,
        memUse: 0,
        cpuSave: 0,
        memSave: 0,
        noRequest: 0,
      };
      n.containers++;
      if (c.cpuRequestCores < 0 || c.memoryRequestBytes < 0) n.noRequest++;
      byNs.set(c.namespace, n);
      if (c.batch || c.init) continue;
      if (c.cpuRequestCores >= 0) {
        n.cpuReq += c.cpuRequestCores * c.replicas;
        n.cpuUse += c.cpuPercentile * c.replicas;
        n.cpuSave += c.cpuSave || 0;
      }
      if (c.memoryRequestBytes >= 0) {
        n.memReq += c.memoryRequestBytes * c.replicas;
        n.memUse += c.memoryPeak * c.replicas;
        n.memSave += c.memSave || 0;
      }
    }
    const signed = (v, f) => (v === undefined ? "" : v < 0 ? "+" + f(-v) : f(v));
    const nsColumns = [
      {
        key: "namespace",
        label: "Namespace",
        value: (n) => n.namespace,
        cell: (n) =>
          el(
            "td",
            {},
            el(
              "a",
              {
                href: "#",
                onclick: (e) => {
                  e.preventDefault();
                  update({ namespace: n.namespace });
                },
              },
              n.namespace,
            ),
          ),
      },
      { key: "containers", label: "Containers", value: (n) => n.containers },
      { key: "noRequest", label: "Without request", value: (n) => n.noRequest },
      { key: "cpuReq", label: "CPU requested", value: (n) => n.cpuReq, cell: (n) => el("td", {}, cores(n.cpuReq)) },
      {
        key: "cpuUse",
        label: "CPU used",
        value: (n) => n.cpuUse,
        cell: (n) => el("td", { title: "Sum of the per-Pod p95 × Pods" }, cores(n.cpuUse)),
      },
      {
        key: "cpuSave",
        label: "CPU freed",
        value: (n) => n.cpuSave,
        cell: (n) => el("td", { title: "+ means more is needed" }, signed(n.cpuSave, cores)),
      },
      { key: "memReq", label: "Memory requested", value: (n) => n.memReq, cell: (n) => el("td", {}, bytes(n.memReq)) },
      {
        key: "memUse",
        label: "Memory used",
        value: (n) => n.memUse,
        cell: (n) => el("td", { title: "Sum of the per-Pod peaks × Pods" }, bytes(n.memUse)),
      },
      {
        key: "memSave",
        label: "Memory freed",
        value: (n) => n.memSave,
        cell: (n) => el("td", { title: "+ means more is needed" }, signed(n.memSave, bytes)),
      },
    ];
    const rows = all.filter(
      (c) => (!ns || c.namespace === ns) && matchesSearch([c.namespace, c.kind, c.workload, c.container], q),
    );
    const columns = [
      { key: "namespace", label: "Namespace", value: (c) => c.namespace, cls: "nowrap" },
      {
        key: "workload",
        label: "Workload",
        value: (c) => `${c.kind}/${c.workload}`,
        cell: (c) =>
          el(
            "td",
            { class: "wrap" },
            objectLink(c.uid, `${c.kind}/${c.workload}`),
            el(
              "div",
              { class: "muted" },
              `${c.sidecar ? "sidecar" : c.init ? "init container" : "container"} ${c.container}`,
              c.template ? `, template of ${c.template}` : "",
              c.requestFromLimit ? ", request = limit" : "",
            ),
          ),
      },
      { key: "replicas", label: "Pods", value: (c) => c.replicas },
      {
        key: "hours",
        label: "Data",
        value: (c) => c.hours,
        cell: (c) =>
          el(
            "td",
            {
              class: "nowrap",
              title:
                (c.batch ? "Hours with runs; the span from the first to the last run counts. " : "") +
                (c.enough ? "" : `Less than ${data.minHours}h: no suggestion`),
            },
            c.batch ? `${c.hours}h in ${Math.round(c.spanHours)}h` : `${c.hours}h`,
          ),
      },
      {
        key: "cpuReq",
        label: "CPU req",
        value: (c) => c.cpuRequestCores,
        cell: (c) =>
          el("td", {}, c.cpuRequest || (c.cpuRequestCores >= 0 ? `${cores(c.cpuRequestCores)} (limit)` : "-")),
      },
      {
        key: "cpuUse",
        label: "CPU p95 / max",
        value: (c) => c.cpuPercentile,
        cell: (c) => el("td", { class: "nowrap" }, `${cores(c.cpuPercentile)} / ${cores(c.cpuMax)}`),
      },
      { key: "cpuSug", label: "→ CPU", value: (c) => c.suggestCpuCores, cell: (c) => el("td", {}, c.suggestCpu || "") },
      {
        key: "memReq",
        label: "Mem req",
        value: (c) => c.memoryRequestBytes,
        cell: (c) =>
          el("td", {}, c.memoryRequest || (c.memoryRequestBytes >= 0 ? `${bytes(c.memoryRequestBytes)} (limit)` : "-")),
      },
      { key: "memUse", label: "Mem peak", value: (c) => c.memoryPeak, cell: (c) => el("td", {}, bytes(c.memoryPeak)) },
      {
        key: "memSug",
        label: "→ Mem",
        value: (c) => c.suggestMemoryBytes,
        cell: (c) => el("td", {}, c.suggestMemory || ""),
      },
      {
        key: "cpuSave",
        label: "CPU freed",
        value: (c) => c.cpuSave,
        cell: (c) =>
          el("td", { title: "(request - suggestion) × Pods; + means more is needed" }, signed(c.cpuSave, cores)),
      },
      {
        key: "memSave",
        label: "Mem freed",
        value: (c) => c.memSave,
        cell: (c) =>
          el("td", { title: "(request - suggestion) × Pods; + means more is needed" }, signed(c.memSave, bytes)),
      },
      {
        key: "command",
        label: "Command",
        value: (c) => c.command || "",
        cell: (c) =>
          el(
            "td",
            {},
            c.command
              ? copyButton(c.command, "copy kubectl")
              : c.aboveLimit
                ? el(
                    "span",
                    {
                      class: "muted",
                      title: "A suggested request is above the container's limit: change the limit too",
                    },
                    "above limit",
                  )
                : c.enough && c.kind === "Rollout"
                  ? el(
                      "span",
                      { class: "muted", title: "kubectl set resources cannot change a Rollout: edit its pod template" },
                      "edit the Rollout",
                    )
                  : c.enough && c.kind === "Job"
                    ? el(
                        "span",
                        {
                          class: "muted",
                          title: "The pod template of a Job cannot be changed: change what creates it",
                        },
                        "Job",
                      )
                    : "",
          ),
      },
    ];
    show(
      el("h1", {}, "Resources"),
      el(
        "p",
        { class: "muted" },
        "Observed use per Pod from the metrics API, suggested requests like ",
        el("span", { class: "mono" }, "konmon suggest-requests"),
        `: CPU = p95 of the hourly averages, memory = peak + 15%. Containers with less than ${data.minHours}h of data get no suggestion. Lowering memory to the peak can cause OOM kills when the load grows; CPU averages hide short spikes.`,
      ),
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Usage of the last",
          select(
            "since",
            since,
            [
              ["24h", "day"],
              ["168h", "7 days"],
              ["720h", "30 days"],
            ],
            (v) => refetch({ since: v }),
          ),
        ),
        el(
          "label",
          {},
          "Data needed",
          select(
            "minHours",
            minHours,
            [
              ["1", "1h"],
              ["24", "24h"],
              ["168", "7 days"],
            ],
            (v) => refetch({ minHours: v }),
          ),
        ),
        ns
          ? el(
              "span",
              {},
              `Namespace ${ns} `,
              el(
                "a",
                {
                  href: "#",
                  onclick: (e) => {
                    e.preventDefault();
                    update({ namespace: null });
                  },
                },
                "all namespaces",
              ),
            )
          : null,
        searchBox(q, "Search workload, container", (v) => update({ q: v })),
      ),
      all.length === 0
        ? el(
            "p",
            { class: "muted" },
            "No usage recorded: konmon run samples the metrics API (metrics-server) once a minute.",
          )
        : null,
      ns ? null : [el("h2", {}, "Namespaces"), localTable(nsColumns, [...byNs.values()], "cpuSave", "desc")],
      el("h2", {}, `Containers (${rows.length})`),
      renderTable(columns, rows, p, (key, dir) => update({ sort: key, dir })),
    );
  };
  render(params);
}

function percentCell(p) {
  if (p === undefined || p === null) return el("td", {});
  const cls = p < 10 ? "level-CRIT" : p < 20 ? "level-WARN" : "";
  return el(
    "td",
    { class: `nowrap ${cls}` },
    el("meter", { min: "0", max: "100", low: "10", high: "20", optimum: "100", value: String(p) }),
    ` ${p.toFixed(1)}%`,
  );
}

async function viewVolumes(params) {
  const token = routing;
  const data = await api("/api/volumes");
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "",
      ns = p.get("namespace") || "";
    const unmounted = p.get("unmounted") === "1";
    const update = (u) => setParams(u, render);
    const rows = data.volumes.filter(
      (v) =>
        (unmounted || v.mounted) &&
        (!ns || v.namespace === ns) &&
        matchesSearch([v.namespace, v.pvc, v.storageClass, v.node, v.pod], q),
    );
    const columns = [
      { key: "namespace", label: "Namespace", value: (v) => v.namespace, cls: "nowrap" },
      {
        key: "pvc",
        label: "PVC",
        value: (v) => v.pvc,
        cell: (v) =>
          el(
            "td",
            { class: "wrap" },
            objectLink(v.uid, v.pvc),
            v.nodeFilesystem
              ? el(
                  "div",
                  {
                    class: "muted",
                    title:
                      "A directory on the node's filesystem (local-path): the numbers are the node's disk, shared by all such volumes",
                  },
                  "node filesystem",
                )
              : null,
          ),
      },
      { key: "storageClass", label: "Class", value: (v) => v.storageClass, cls: "nowrap" },
      {
        key: "capacity",
        label: "Size",
        value: (v) => v.capacityBytes ?? -1,
        cell: (v) => el("td", { class: "nowrap" }, v.capacityBytes ? bytes(v.capacityBytes) : v.requested || ""),
      },
      {
        key: "used",
        label: "Used",
        value: (v) => v.usedBytes ?? -1,
        cell: (v) => el("td", { class: "nowrap" }, v.usedBytes !== undefined ? bytes(v.usedBytes) : ""),
      },
      { key: "free", label: "Free", value: (v) => v.freePercent ?? 101, cell: (v) => percentCell(v.freePercent) },
      {
        key: "inodes",
        label: "Inodes free",
        value: (v) => v.inodesFreePercent ?? 101,
        cell: (v) => percentCell(v.inodesFreePercent),
      },
      {
        key: "growth",
        label: "Growth/day",
        value: (v) => v.growthBytesPerDay,
        cell: (v) =>
          el(
            "td",
            {
              class: "nowrap",
              title: v.growthSince
                ? `a line through the hourly samples since ${new Date(v.growthSince).toLocaleString()}`
                : "",
            },
            v.growthBytesPerDay === undefined
              ? ""
              : v.growthBytesPerDay < 0
                ? "-" + bytes(-v.growthBytesPerDay)
                : bytes(v.growthBytesPerDay),
          ),
      },
      {
        key: "fullAt",
        label: "Full at",
        value: (v) => v.fullAt || "9999",
        cell: (v) =>
          el(
            "td",
            {
              class:
                "nowrap " + (v.fullAt && new Date(v.fullAt) - new Date(data.now) < 7 * 86400000 ? "level-CRIT" : ""),
            },
            v.fullAt ? `${new Date(v.fullAt).toLocaleDateString()} (${ago(v.fullAt, data.now)})` : "",
          ),
      },
      {
        key: "node",
        label: "Node / Pod",
        value: (v) => v.node || "",
        cell: (v) => el("td", { class: "wrap" }, v.node || "", v.pod ? el("div", { class: "muted" }, v.pod) : null),
      },
    ];
    const mounted = data.volumes.filter((v) => v.mounted).length;
    show(
      el("h1", {}, "Volumes"),
      el(
        "p",
        { class: "muted" },
        "The usage of the volumes of PersistentVolumeClaims from the kubelets, as konmon run stored it (hourly); the growth is a line through the samples of the last 3 days, full at is when no byte is free at that growth (only for steady growth).",
      ),
      data.note
        ? el(
            "p",
            { class: "error" },
            data.note,
            data.volumes.length ? " The PVCs are listed under \u201cnot mounted\u201d." : "",
          )
        : null,
      data.newest && !data.note && new Date(data.now) - new Date(data.newest) > 2 * 3600000
        ? el(
            "p",
            { class: "error" },
            `The newest sample is from ${new Date(data.newest).toLocaleString()}: is konmon run running?`,
          )
        : null,
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Namespace",
          select(
            "namespace",
            ns,
            facetOptions(data.volumes, (v) => v.namespace, "all"),
            (v) => update({ namespace: v }),
          ),
        ),
        searchBox(q, "Search PVC, class, node", (v) => update({ q: v })),
        el(
          "label",
          {},
          el("input", {
            type: "checkbox",
            checked: unmounted,
            onchange: (e) => update({ unmounted: e.target.checked }),
          }),
          `not mounted (${data.volumes.length - mounted})`,
        ),
      ),
      el("p", { class: "count" }, `${rows.length} volumes`),
      // Without a sort: the server's order, the fullest (of space or inodes) first.
      renderTable(columns, rows, p, (key, dir) => update({ sort: key, dir })),
    );
  };
  render(params);
}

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
              ? link("objects", { namespace: n.namespace }, n.namespace)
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

const workloadResource = {
  Deployment: "deployments.apps",
  StatefulSet: "statefulsets.apps",
  DaemonSet: "daemonsets.apps",
  ReplicaSet: "replicasets.apps",
  Job: "jobs.batch",
  CronJob: "cronjobs.batch",
  Rollout: "rollouts.argoproj.io",
};

function ownerLink(namespace, owner) {
  if (!owner) return "";
  const [kind, name] = owner.split("/");
  const res = workloadResource[kind];
  return res
    ? el("a", { href: hashFor("objects", [], new URLSearchParams({ resource: res, namespace, q: name })) }, owner)
    : owner;
}

async function viewPods(params) {
  const token = routing;
  const data = await api("/api/pods");
  if (token !== routing) return;
  const healthy = (p) => (p.status === "Running" && p.ready === p.containers) || p.status === "Completed";
  const render = (p) => {
    const q = p.get("q") || "",
      ns = p.get("namespace") || "",
      status = p.get("status") || "",
      node = p.get("node") || "";
    const problems = p.get("problems") === "1";
    const update = (u) => setParams(u, render);
    const rows = data
      .filter(
        (x) =>
          (!ns || x.namespace === ns) &&
          (!status || x.status === status) &&
          (!node || x.node === node) &&
          (!problems || !healthy(x)) &&
          matchesSearch([x.namespace, x.name, x.owner, x.node, x.status, x.lastTermination], q),
      )
      .map((x) => ({ ...x, _class: healthy(x) ? "" : "problem" }));
    const columns = [
      { key: "namespace", label: "Namespace", value: (x) => x.namespace, cls: "nowrap" },
      {
        key: "name",
        label: "Pod",
        value: (x) => x.name,
        cell: (x) => el("td", { class: "wrap" }, objectLink(x.uid, x.name)),
      },
      {
        key: "owner",
        label: "Workload",
        value: (x) => x.owner || "",
        cell: (x) => el("td", { class: "wrap" }, ownerLink(x.namespace, x.owner)),
      },
      {
        key: "status",
        label: "Status",
        value: (x) => x.status,
        cell: (x) => el("td", { class: "nowrap" + (healthy(x) ? "" : " level-WARN") }, x.status),
      },
      {
        key: "ready",
        label: "Ready",
        value: (x) => x.ready / Math.max(x.containers, 1),
        cell: (x) => el("td", {}, `${x.ready}/${x.containers}`),
      },
      { key: "restarts", label: "Restarts", value: (x) => x.restarts },
      {
        key: "lastTermination",
        label: "Last termination",
        value: (x) => x.lastTerminatedAt || "",
        cell: (x) =>
          el(
            "td",
            { class: x.lastTermination?.startsWith("OOMKilled") ? "level-CRIT" : "" },
            x.lastTermination || "",
            x.lastTerminatedMemoryLimit && x.lastTermination?.startsWith("OOMKilled")
              ? ` at a limit of ${x.lastTerminatedMemoryLimit}`
              : "",
            x.lastTerminatedAt
              ? el(
                  "div",
                  { class: "muted", title: x.lastTerminatedAt },
                  `${x.lastTerminatedContainer}, ${ago(x.lastTerminatedAt)}`,
                  x.byReboot ? ", the node rebooted" : "",
                )
              : null,
          ),
      },
      {
        key: "node",
        label: "Node",
        value: (x) => x.node || "",
        cell: (x) =>
          el(
            "td",
            { class: "nowrap" },
            x.node
              ? el("a", { href: hashFor("objects", [], new URLSearchParams({ resource: "nodes", q: x.node })) }, x.node)
              : "",
          ),
      },
      { key: "createdAt", label: "Age", value: (x) => x.createdAt || "", cell: (x) => timeCell(x.createdAt) },
    ];
    show(
      el("h1", {}, "Pods"),
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Namespace",
          select(
            "namespace",
            ns,
            facetOptions(data, (x) => x.namespace, "all"),
            (v) => update({ namespace: v }),
          ),
        ),
        el(
          "label",
          {},
          "Status",
          select(
            "status",
            status,
            facetOptions(data, (x) => x.status, "all"),
            (v) => update({ status: v }),
          ),
        ),
        el(
          "label",
          {},
          "Node",
          select(
            "node",
            node,
            facetOptions(data, (x) => x.node, "all"),
            (v) => update({ node: v }),
          ),
        ),
        searchBox(q, "Search pod, workload, node, reason", (v) => update({ q: v })),
        el(
          "label",
          { title: "Not running with all containers ready, and not completed" },
          el("input", { type: "checkbox", checked: problems, onchange: (e) => update({ problems: e.target.checked }) }),
          "only problems",
        ),
      ),
      el("p", { class: "count" }, `${rows.length} pods`, ` (${rows.filter((x) => !healthy(x)).length} with problems)`),
      // The newest termination first: old restarts (a reboot weeks ago) are no news.
      renderTable(
        columns,
        rows,
        p.get("sort") ? p : new URLSearchParams({ sort: "lastTermination", dir: "desc" }),
        (key, dir) => update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}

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
            { class: "nowrap", title: e.at },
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
      el("h1", {}, "Events"),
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

async function viewImages(params) {
  const token = routing;
  const data = await api("/api/images");
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "",
      only = p.get("only") || "";
    const update = (u) => setParams(u, render);
    const drift = (i) => i.imageIDs.length > 1;
    const rows = data
      .filter(
        (i) =>
          (only !== "floating" || i.floating) &&
          (only !== "drift" || drift(i)) &&
          matchesSearch([i.image, ...i.workloads], q),
      )
      .map((i) => ({ ...i, _class: i.floating || drift(i) ? "problem" : "" }));
    const columns = [
      {
        key: "repository",
        label: "Repository",
        value: (i) => i.repository,
        cell: (i) => el("td", { class: "wrap mono", title: "As written: " + i.spellings.join(", ") }, i.repository),
      },
      {
        key: "tag",
        label: "Tag",
        value: (i) => i.tag || "",
        cell: (i) =>
          el(
            "td",
            {
              class: "mono" + (i.floating ? " level-WARN" : ""),
              title: i.floating
                ? "No tag or latest: which image runs depends on when the node pulled it"
                : i.digest || "",
            },
            i.digest ? `${i.tag || ""}@${i.digest.slice(0, 19)}…` : i.tag,
          ),
      },
      { key: "pods", label: "Pods", value: (i) => i.pods },
      {
        key: "digests",
        label: "Digests",
        value: (i) => i.imageIDs.length,
        cell: (i) =>
          el(
            "td",
            { class: drift(i) ? "level-WARN" : "", title: i.imageIDs.join("\n") || "not reported yet" },
            String(i.imageIDs.length),
            drift(i) ? " (the same name, different images)" : "",
            i.localIDs
              ? el(
                  "div",
                  { class: "muted", title: "Image IDs without a registry digest: loaded onto the node, not pulled" },
                  `+${i.localIDs} local`,
                )
              : null,
          ),
      },
      {
        key: "workloads",
        label: "Workloads",
        value: (i) => i.workloads.length,
        cell: (i) =>
          el(
            "td",
            { class: "msg" },
            i.workloads.slice(0, 4).map((w, n) => {
              const [ns, owner] = w.split(" ");
              return [n ? ", " : "", ownerLink(ns, owner) || owner, el("span", { class: "muted" }, ` (${ns})`)];
            }),
            i.workloads.length > 4 ? ` and ${i.workloads.length - 4} more` : "",
          ),
      },
    ];
    show(
      el("h1", {}, "Images"),
      el(
        "p",
        { class: "muted" },
        "The images of the Pods which are not finished (names normalized: nginx is docker.io/library/nginx:latest), with the registry digests the kubelets report: more than one for one name means the Pods run different images under it, usually a tag pushed again.",
      ),
      el(
        "div",
        { class: "controls" },
        searchBox(q, "Search image, workload", (v) => update({ q: v })),
        el(
          "label",
          {},
          "Only",
          select(
            "only",
            only,
            [
              ["", "all"],
              ["floating", `no tag or latest (${data.filter((i) => i.floating).length})`],
              ["drift", `several digests (${data.filter(drift).length})`],
            ],
            (v) => update({ only: v }),
          ),
        ),
      ),
      el("p", { class: "count" }, `${rows.length} images`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "pods", dir: "desc" }), (key, dir) =>
        update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}

// shareCell is a meter of used against total, with the numbers.
function shareCell(used, total, f) {
  const pct = total ? Math.round((100 * used) / total) : 0;
  return el(
    "td",
    { class: "nowrap" + (pct >= 90 ? " level-WARN" : "") },
    el("meter", {
      min: "0",
      max: String(total || 1),
      high: String(0.9 * (total || 1)),
      optimum: "0",
      value: String(used),
    }),
    ` ${f(used)} / ${f(total)} (${pct}%)`,
  );
}

async function viewNodes(params) {
  const token = routing;
  const data = await api("/api/nodes");
  if (token !== routing) return;
  const bad = (n) => n.ready !== "True" || n.problems.length > 0 || n.unschedulable;
  const render = (p) => {
    const q = p.get("q") || "";
    const problems = p.get("problems") === "1";
    const update = (u) => setParams(u, render);
    const rows = data
      .filter((n) => (!problems || bad(n)) && matchesSearch([n.name, ...n.roles, n.kubelet, ...n.taints], q))
      .map((n) => ({ ...n, _class: bad(n) ? "problem" : "" }));
    const columns = [
      {
        key: "name",
        label: "Node",
        value: (n) => n.name,
        cell: (n) =>
          el(
            "td",
            { class: "wrap" },
            objectLink(n.uid, n.name),
            n.roles.length ? el("div", { class: "muted" }, n.roles.join(", ")) : null,
          ),
      },
      {
        key: "ready",
        label: "Ready",
        value: (n) => n.ready,
        cell: (n) =>
          el(
            "td",
            { class: n.ready === "True" ? "" : "level-CRIT" },
            n.ready,
            n.unschedulable ? el("div", { class: "level-WARN" }, "unschedulable") : null,
            n.problems.length ? el("div", { class: "level-WARN" }, n.problems.join(", ")) : null,
          ),
      },
      {
        key: "cpu",
        label: "CPU requested",
        value: (n) => (n.allocatableCpu ? n.requestedCpu / n.allocatableCpu : 0),
        cell: (n) => shareCell(n.requestedCpu, n.allocatableCpu, cores),
      },
      {
        key: "memory",
        label: "Memory requested",
        value: (n) => (n.allocatableMemory ? n.requestedMemory / n.allocatableMemory : 0),
        cell: (n) => shareCell(n.requestedMemory, n.allocatableMemory, bytes),
      },
      {
        key: "pods",
        label: "Pods",
        value: (n) => n.pods,
        cell: (n) =>
          el(
            "td",
            {},
            el("a", { href: hashFor("pods", [], new URLSearchParams({ node: n.name })) }, String(n.pods)),
            ` / ${n.allocatablePods}`,
          ),
      },
      { key: "kubelet", label: "Kubelet", value: (n) => n.kubelet, cls: "nowrap" },
      {
        key: "lastReboot",
        label: "Last reboot",
        value: (n) => n.lastReboot || "",
        cell: (n) =>
          el(
            "td",
            { title: n.reboots.length ? `${n.reboots.length} reboots seen by konmon` : "none seen by konmon" },
            n.lastReboot ? ago(n.lastReboot) : "",
          ),
      },
      {
        key: "taints",
        label: "Taints",
        value: (n) => n.taints.join(","),
        cell: (n) => el("td", { class: "wrap mono" }, n.taints.join(", ")),
      },
      { key: "createdAt", label: "Age", value: (n) => n.createdAt || "", cell: (n) => timeCell(n.createdAt) },
    ];
    const versions = new Map();
    for (const n of data) if (n.kubelet) versions.set(n.kubelet, (versions.get(n.kubelet) || 0) + 1);
    const versionList = [...versions.keys()].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
    show(
      el("h1", {}, "Nodes"),
      el(
        "p",
        { class: "muted" },
        "Requests of the Pods scheduled on each Node (not finished ones) against what it can allocate; conditions which are not healthy; reboots konmon saw.",
      ),
      versions.size > 1
        ? el(
            "p",
            { class: "level-WARN" },
            `${versions.size} kubelet versions: ${versionList.map((v) => `${v} (${versions.get(v)} nodes)`).join(", ")}`,
          )
        : null,
      el(
        "div",
        { class: "controls" },
        searchBox(q, "Search node, role, kubelet, taint", (v) => update({ q: v })),
        el(
          "label",
          {},
          el("input", { type: "checkbox", checked: problems, onchange: (e) => update({ problems: e.target.checked }) }),
          `only problems (${data.filter(bad).length})`,
        ),
      ),
      el("p", { class: "count" }, `${rows.length} nodes`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "cpu", dir: "desc" }), (key, dir) =>
        update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}

// lowestFree: the lower of free space and free inodes, in words.
function lowestFree(v) {
  const space = v.freePercent,
    inodes = v.inodesFreePercent;
  if (inodes !== undefined && (space === undefined || inodes < space)) return `${inodes.toFixed(0)}% inodes free`;
  return space !== undefined ? `${space.toFixed(0)}% free` : "";
}

function card(title, href, ...body) {
  return el("section", { class: "card" }, el("h2", {}, href ? el("a", { href }, title) : title), ...body);
}

async function viewOverview() {
  const token = routing;
  const o = await api("/api/overview");
  if (token !== routing) return;
  const link = (view, params, text) => el("a", { href: hashFor(view, [], new URLSearchParams(params)) }, text);
  const alerting = (o.levels.CRIT || 0) + (o.levels.UNKNOWN || 0) + (o.levels.WARN || 0);
  show(
    el("h1", {}, "Overview"),
    el(
      "div",
      { class: "cards" },
      card(
        "Findings",
        "#/findings",
        el(
          "p",
          { class: "big" },
          alerting
            ? LEVELS.filter((l) => l !== "INFO" && o.levels[l]).map((l, i) => [
                i ? " " : "",
                el("span", { class: `level level-${l}` }, `${o.levels[l]} ${l}`),
              ])
            : "no alerting finding",
          o.levels.INFO ? el("span", { class: "muted" }, ` · ${o.levels.INFO} INFO`) : null,
        ),
        el(
          "ul",
          { class: "plain" },
          o.checks
            .slice(0, 6)
            .map((c) =>
              el(
                "li",
                {},
                levelSpan(c.worst),
                " ",
                link("findings", { check: c.check, level: "all" }, c.check),
                el("span", { class: "muted" }, ` ${c.count}`),
              ),
            ),
        ),
        el(
          "p",
          { class: "muted" },
          `${o.opened24h} opened in the last day · `,
          link("events", { since: "24h" }, "events"),
        ),
      ),
      card(
        "Pods",
        "#/pods?problems=1",
        el(
          "p",
          { class: "big" },
          `${o.pods} Pods`,
          o.podProblemCount ? el("span", { class: "level-WARN" }, ` · ${o.podProblemCount} with problems`) : "",
        ),
        el(
          "ul",
          { class: "plain" },
          o.podProblems.map((p) =>
            el(
              "li",
              {},
              objectLink(p.uid, `${p.namespace}/${p.name}`),
              el("span", { class: "muted" }, ` ${p.status}, ${p.restarts} restarts`),
            ),
          ),
        ),
        el("p", { class: "muted" }, `${o.restarted24h} with a container terminated in the last day`),
      ),
      card(
        "Nodes",
        "#/nodes",
        el(
          "p",
          { class: "big" },
          `${o.nodes.length} Nodes`,
          o.nodes.filter((n) => n.ready !== "True").length
            ? el("span", { class: "level-CRIT" }, ` · ${o.nodes.filter((n) => n.ready !== "True").length} not ready`)
            : "",
        ),
        el(
          "table",
          { class: "compact" },
          el(
            "tbody",
            {},
            o.nodes
              .slice()
              .sort((a, b) => b.requestedCpu / (b.allocatableCpu || 1) - a.requestedCpu / (a.allocatableCpu || 1))
              .slice(0, 8)
              .map((n) =>
                el(
                  "tr",
                  {},
                  el("td", {}, objectLink(n.uid, n.name)),
                  shareCell(n.requestedCpu, n.allocatableCpu, cores),
                  shareCell(n.requestedMemory, n.allocatableMemory, bytes),
                ),
              ),
          ),
        ),
      ),
      card(
        "Volumes",
        "#/volumes",
        o.volumeNote
          ? el("p", { class: "muted" }, o.volumeNote)
          : el(
              "p",
              { class: "big" },
              `${o.volumes} mounted`,
              o.fullVolumes.length
                ? el("span", { class: "level-WARN" }, ` · ${o.fullVolumes.length} nearly full or filling`)
                : "",
            ),
        el(
          "ul",
          { class: "plain" },
          o.fullVolumes.map((v) =>
            el(
              "li",
              {},
              objectLink(v.uid, `${v.namespace}/${v.pvc}`),
              el("span", { class: "muted" }, ` ${lowestFree(v)}${v.fullAt ? ", full " + ago(v.fullAt, o.now) : ""}`),
            ),
          ),
        ),
      ),
      card(
        "Changes",
        "#/changes",
        el("p", { class: "big" }, `${o.changes1h} in the last hour`),
        el(
          "p",
          { class: "muted" },
          `${o.changes24h} in the last day (status changes included) · `,
          link("changes", { since: "1h" }, "the last hour"),
        ),
      ),
    ),
  );
}

async function viewTypes(params) {
  const token = routing;
  resourcesCache = undefined;
  const types = await resources();
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "";
    const rows = types.filter((t) => matchesSearch([t.resource, t.kind], q));
    const columns = [
      {
        key: "resource",
        label: "Resource",
        value: (t) => t.resource,
        cell: (t) =>
          el(
            "td",
            {},
            el("a", { href: hashFor("objects", [], new URLSearchParams({ resource: t.resource })) }, t.resource),
          ),
      },
      { key: "kind", label: "Kind", value: (t) => t.kind },
      { key: "objects", label: "Objects", value: (t) => t.objects },
      { key: "deleted", label: "Deleted", value: (t) => t.deleted },
    ];
    show(
      el("h1", {}, "Types"),
      el(
        "div",
        { class: "controls" },
        searchBox(q, "Search types", (v) => setParams({ q: v }, render)),
      ),
      el("p", { class: "count" }, `${rows.length} types`),
      renderTable(columns, rows, p, (key, dir) => setParams({ sort: key, dir }, render)),
    );
  };
  render(params);
}

// timeline returns the events of an object, newest first.
function timeline(o) {
  const ev = [];
  const add = (at, kind, text, extra) => at && ev.push({ at, kind, text, ...extra });
  add(o.createdAt, "object", "created (creationTimestamp)");
  add(o.firstSeen, "object", "first seen by konmon");
  add(o.deletedAt, "object", "deleted");
  for (const c of o.conditions) {
    const text =
      c.change === "removed"
        ? `condition ${c.type} removed`
        : `condition ${c.type}=${c.status}${c.reason ? " " + c.reason : ""}${c.message ? ": " + c.message : ""}`;
    add(c.observedAt, "condition", text);
  }
  for (const f of o.findings) {
    add(f.firstSeen, "finding", `finding opened: ${f.message} [${f.check}]`, { level: f.level });
    add(f.resolved, "finding", `finding resolved: ${f.message} [${f.check}]`, { level: "resolved" });
  }
  o.revisions.forEach((r, i) => {
    const first = i === o.revisions.length - 1 && o.revisionCount === o.revisions.length;
    add(
      r.observedAt,
      "revision",
      first ? `first stored revision ${r.resourceVersion}` : `changed: resourceVersion ${r.resourceVersion}`,
      { rv: r.resourceVersion },
    );
  });
  // Newest first; at the same time, later added events first (stable).
  ev.forEach((e, i) => (e.i = i));
  return ev.sort((a, b) => new Date(b.at) - new Date(a.at) || b.i - a.i);
}

function diffPre(text) {
  const pre = el("pre", {});
  for (const line of text.split("\n")) {
    let cls = "";
    if (line.startsWith("+") && !line.startsWith("+++")) cls = "add";
    else if (line.startsWith("-") && !line.startsWith("---")) cls = "del";
    else if (line.startsWith("@@")) cls = "hunk";
    pre.append(cls ? el("span", { class: cls }, line) : document.createTextNode(line + "\n"));
  }
  return pre;
}

const kindOfResource = Object.fromEntries(Object.entries(workloadResource).map(([k, v]) => [v, k]));

// copyButton copies text to the clipboard, or shows it to copy by hand.
function copyButton(text, label) {
  return el(
    "button",
    {
      title: text,
      onclick: async (e) => {
        try {
          await navigator.clipboard.writeText(text);
          e.target.textContent = "copied";
        } catch {
          window.prompt("Copy:", text);
        }
      },
    },
    label || "copy",
  );
}

// kubectlCommands for an object: to look at it live in the cluster.
function kubectlCommands(o) {
  const ns = o.namespace ? ` -n ${o.namespace}` : "";
  const ref = `${o.resource}/${o.name}`;
  const cmds = [`kubectl get${ns} ${ref} -o yaml`, `kubectl describe${ns} ${ref}`, `kubectl events${ns} --for ${ref}`];
  if (o.resource === "pods")
    cmds.push(
      `kubectl logs${ns} ${o.name} --all-containers --prefix`,
      `kubectl logs${ns} ${o.name} --all-containers --prefix --previous`,
    );
  // kubectl logs knows the built-in controllers (one of their Pods), not
  // CronJobs or custom resources.
  if (
    ["deployments.apps", "statefulsets.apps", "daemonsets.apps", "replicasets.apps", "jobs.batch"].includes(o.resource)
  ) {
    cmds.push(`kubectl logs${ns} ${o.kind.toLowerCase()}/${o.name} --all-containers --prefix`);
  }
  return el(
    "ul",
    { class: "objects" },
    cmds.map((c) => el("li", {}, el("code", {}, c), " ", copyButton(c))),
  );
}

// rollouts shows the revisions of a Deployment: its ReplicaSets, the
// newest first, with what changed in the pod template.
function rollouts(o) {
  const box = el("div", {}, el("h2", {}, "Rollouts"), el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(o.uid)}/rollouts`)
    .then((revs) => {
      fill(
        box,
        el("h2", {}, `Rollouts (${revs.length})`),
        revs.length
          ? el(
              "div",
              { class: "table-wrap" },
              el(
                "table",
                {},
                el(
                  "thead",
                  {},
                  el(
                    "tr",
                    {},
                    ["Revision", "ReplicaSet", "Pods", "Created", "Images", ""].map((h) =>
                      el("th", { class: "plain" }, h),
                    ),
                  ),
                ),
                el(
                  "tbody",
                  {},
                  revs.map((x, i) => {
                    const row = el(
                      "tr",
                      { class: x.replicas && !x.deletedAt ? "" : "resolved" },
                      el(
                        "td",
                        { title: x.was ? `also revision ${x.was} before (rollbacks)` : "" },
                        x.revision ? String(x.revision) : "?",
                        x.was ? el("div", { class: "muted" }, `was ${x.was}`) : null,
                      ),
                      el(
                        "td",
                        { class: "wrap" },
                        objectLink(x.uid, x.name),
                        x.deletedAt ? el("div", { class: "muted" }, "deleted") : null,
                      ),
                      el("td", {}, `${x.readyReplicas}/${x.replicas}`),
                      timeCell(x.createdAt),
                      el("td", { class: "mono wrap" }, x.images.join(", ")),
                      el(
                        "td",
                        {},
                        x.diff
                          ? el(
                              "button",
                              {
                                onclick: () => {
                                  const next = row.nextSibling;
                                  if (next && next.classList.contains("diff-row")) {
                                    next.remove();
                                    return;
                                  }
                                  row.after(
                                    el("tr", { class: "diff-row" }, el("td", { colspan: "6" }, diffPre(x.diff))),
                                  );
                                },
                              },
                              x.gapBefore ? "what changed (revisions between are not stored)" : "what changed",
                            )
                          : i === revs.length - 1
                            ? el("span", { class: "muted" }, "oldest stored")
                            : "",
                      ),
                    );
                    return row;
                  }),
                ),
              ),
            )
          : el("p", { class: "muted" }, "No ReplicaSet of it is stored."),
      );
    })
    .catch((err) => fill(box, el("h2", {}, "Rollouts"), el("p", { class: "error" }, err.message)));
  return box;
}

// workloadPods shows the Pods of a workload (by owner) or of a Service
// (by its selector), the open findings of the workload and its Pods, and
// the usage of its containers; null for other objects.
function workloadPods(o) {
  const kind = kindOfResource[o.resource];
  let query;
  if (o.deletedAt) return null;
  if (kind) query = new URLSearchParams({ namespace: o.namespace, owner: `${kind}/${o.name}` });
  else if (o.resource === "services" && o.selector)
    query = new URLSearchParams({ namespace: o.namespace, selector: o.selector });
  else return null;
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  Promise.all([api("/api/pods?" + query), kind ? api(`/api/usage?namespace=${encodeURIComponent(o.namespace)}`) : null])
    .then(async ([pods, usage]) => {
      const uids = [o.uid, ...pods.map((p) => p.uid)];
      const mine = (await api("/api/findings?uids=" + encodeURIComponent(uids.join(",")))).findings;
      // The usage is recorded per workload: a ReplicaSet's or a CronJob's
      // Job's is that of its Deployment or CronJob.
      const owners = new Set([`${kind}/${o.name}`, ...pods.map((p) => p.owner).filter(Boolean)]);
      const containers = usage ? usage.containers.filter((c) => owners.has(`${c.kind}/${c.workload}`)) : [];
      fill(
        box,
        el(
          "h2",
          {},
          `Pods (${pods.length})`,
          o.selector ? el("span", { class: "muted" }, ` selected by ${o.selector}`) : null,
        ),
        pods.length
          ? localTable(
              [
                {
                  key: "name",
                  label: "Pod",
                  value: (x) => x.name,
                  cell: (x) => el("td", { class: "wrap" }, objectLink(x.uid, x.name)),
                },
                { key: "status", label: "Status", value: (x) => x.status },
                {
                  key: "ready",
                  label: "Ready",
                  value: (x) => x.ready,
                  cell: (x) => el("td", {}, `${x.ready}/${x.containers}`),
                },
                { key: "restarts", label: "Restarts", value: (x) => x.restarts },
                {
                  key: "last",
                  label: "Last termination",
                  value: (x) => x.lastTerminatedAt || "",
                  cell: (x) =>
                    el(
                      "td",
                      {},
                      x.lastTermination || "",
                      x.lastTerminatedAt ? el("div", { class: "muted" }, ago(x.lastTerminatedAt)) : null,
                    ),
                },
                { key: "node", label: "Node", value: (x) => x.node || "" },
                { key: "createdAt", label: "Age", value: (x) => x.createdAt || "", cell: (x) => timeCell(x.createdAt) },
              ],
              pods,
              "name",
            )
          : el("p", { class: "muted" }, "No Pod stored."),
        el("h2", {}, `Open findings of it and its Pods (${mine.length})`),
        mine.length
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
                  key: "name",
                  label: "Object",
                  value: (f) => f.name,
                  cell: (f) => el("td", { class: "wrap" }, objectLink(f.uid, f.name)),
                },
                { key: "check", label: "Check", value: (f) => f.check },
                { key: "message", label: "Message", value: (f) => f.message, cls: "msg" },
              ],
              mine,
              "level",
            )
          : el("p", { class: "muted" }, "None."),
        kind
          ? [
              el("h2", {}, "Resources"),
              containers.length
                ? localTable(
                    [
                      { key: "container", label: "Container", value: (c) => c.container },
                      {
                        key: "cpu",
                        label: "CPU req / p95 / → ",
                        value: (c) => c.cpuPercentile,
                        cell: (c) =>
                          el(
                            "td",
                            { title: c.enough ? "" : "Too little data for a suggestion" },
                            `${c.cpuRequest || "-"} / ${cores(c.cpuPercentile)} / ${c.suggestCpu || "–"}`,
                          ),
                      },
                      {
                        key: "mem",
                        label: "Memory req / peak / →",
                        value: (c) => c.memoryPeak,
                        cell: (c) =>
                          el(
                            "td",
                            { title: c.enough ? "" : "Too little data for a suggestion" },
                            `${c.memoryRequest || "-"} / ${bytes(c.memoryPeak)} / ${c.suggestMemory || "–"}`,
                          ),
                      },
                      {
                        key: "cmd",
                        label: "",
                        value: (c) => c.command || "",
                        cell: (c) => el("td", {}, c.command ? copyButton(c.command, "copy kubectl") : ""),
                      },
                    ].concat(
                      owners.size > 1
                        ? [{ key: "workload", label: "Workload", value: (c) => `${c.kind}/${c.workload}` }]
                        : [],
                    ),
                    containers,
                    "container",
                  )
                : el("p", { class: "muted" }, "No usage recorded (konmon run samples the metrics API)."),
            ]
          : null,
      );
    })
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

async function viewObject(args, params) {
  const uid = args[0];
  const token = routing;
  const o = await api("/api/objects/" + encodeURIComponent(uid));
  if (token !== routing) return;
  const findingRows = o.findings.map((f) => ({ ...f, _class: f.resolved ? "resolved" : "" }));
  const relatedBox = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  const podsBox = workloadPods(o);
  const rolloutBox = o.resource === "deployments.apps" ? rollouts(o) : null;
  const commands = kubectlCommands(o);
  const nodeBox =
    o.resource === "nodes" && !o.deletedAt ? el("div", {}, el("p", { class: "muted" }, "Loading…")) : null;
  if (nodeBox) {
    api(`/api/nodes/${encodeURIComponent(o.name)}`)
      .then((n) => {
        const share = (used, total, f) => [
          el("meter", {
            min: "0",
            max: String(total || 1),
            high: String(0.9 * (total || 1)),
            optimum: "0",
            value: String(used),
          }),
          ` ${f(used)} of ${f(total)} (${total ? Math.round((100 * used) / total) : 0}%)`,
        ];
        fill(
          nodeBox,
          el(
            "dl",
            { class: "meta" },
            el("dt", {}, "CPU requested"),
            el("dd", {}, share(n.requestedCpu, n.allocatableCpu, cores)),
            el("dt", {}, "Memory requested"),
            el("dd", {}, share(n.requestedMemory, n.allocatableMemory, bytes)),
            el("dt", {}, "Pods"),
            el(
              "dd",
              {},
              el("a", { href: hashFor("pods", [], new URLSearchParams({ node: o.name })) }, `${n.pods} scheduled`),
              ` of at most ${n.allocatablePods} (not counting finished Pods)`,
            ),
            el("dt", {}, "Reboots"),
            el(
              "dd",
              {},
              n.reboots.length
                ? n.reboots.map((t, i) => [i ? ", " : "", el("span", { title: t }, ago(t))])
                : "none seen by konmon",
            ),
          ),
        );
      })
      .catch((err) => fill(nodeBox, el("p", { class: "error" }, err.message)));
  }
  api(`/api/objects/${encodeURIComponent(uid)}/related`)
    .then((rel) => {
      const list = (title, objs) =>
        objs.length
          ? [
              el("h3", {}, title),
              el(
                "ul",
                { class: "objects" },
                objs.map((x) =>
                  el("li", {}, objectLink(x.uid, `${x.kind} ${x.namespace ? x.namespace + "/" : ""}${x.name}`)),
                ),
              ),
            ]
          : null;
      fill(
        relatedBox,
        list("Owners", rel.owners),
        rel.missing.length
          ? el("p", { class: "muted" }, `Owners which are not stored: ${rel.missing.join(", ")}`)
          : null,
        list(`Owned objects${rel.more ? " (the first 200)" : ""}`, rel.owned),
        rel.owners.length + rel.owned.length + rel.missing.length === 0
          ? el("p", { class: "muted" }, "No owner and no owned objects.")
          : null,
      );
    })
    .catch((err) => fill(relatedBox, el("p", { class: "error" }, err.message)));
  const events = timeline(o);
  const kinds = ["condition", "finding", "revision", "object"];
  const shown = new Set(kinds);
  const timelineBox = el("div", {});
  const renderTimeline = () => {
    const rows = events.filter((e) => shown.has(e.kind));
    fill(
      timelineBox,
      el(
        "div",
        { class: "controls" },
        kinds.map((k) =>
          el(
            "label",
            {},
            el("input", {
              type: "checkbox",
              checked: shown.has(k),
              onchange: (e) => {
                e.target.checked ? shown.add(k) : shown.delete(k);
                renderTimeline();
              },
            }),
            `${k}s (${events.filter((e) => e.kind === k).length})`,
          ),
        ),
      ),
      rows.length
        ? el(
            "div",
            { class: "table-wrap" },
            el(
              "table",
              { class: "timeline" },
              el(
                "tbody",
                {},
                rows.slice(0, 500).map((e) =>
                  el(
                    "tr",
                    { class: e.level === "resolved" ? "resolved" : "" },
                    el("td", { class: "nowrap", title: new Date(e.at).toISOString() }, new Date(e.at).toLocaleString()),
                    el("td", { class: "nowrap muted" }, ago(e.at)),
                    el(
                      "td",
                      {},
                      e.level && e.level !== "resolved" ? [levelSpan(e.level), " "] : null,
                      e.text,
                      e.rv
                        ? [
                            " ",
                            el(
                              "a",
                              {
                                href: "#",
                                onclick: (ev) => {
                                  ev.preventDefault();
                                  const sel = main().querySelector("select.revisions");
                                  if (sel) sel.value = e.rv;
                                  showRevision(e.rv);
                                  revBox.scrollIntoView();
                                },
                              },
                              "diff",
                            ),
                          ]
                        : null,
                    ),
                  ),
                ),
              ),
            ),
          )
        : el("p", { class: "muted" }, "Nothing recorded."),
      rows.length > 500 ? el("p", { class: "muted" }, `The newest 500 of ${rows.length} events.`) : null,
      o.revisionCount > o.revisions.length && o.revisions.length
        ? el(
            "p",
            { class: "muted" },
            `Revisions before ${new Date(o.revisions[o.revisions.length - 1].observedAt).toLocaleString()} are not shown.`,
          )
        : null,
    );
  };
  const revBox = el("div", {});
  const showRevision = async (rv, base) => {
    fill(revBox, el("p", { class: "muted" }, "Loading…"));
    try {
      const r = await api(
        `/api/objects/${encodeURIComponent(uid)}/revisions/${encodeURIComponent(rv)}` +
          (base ? `?base=${encodeURIComponent(base)}` : ""),
      );
      // Compare with any stored revision, not only the one before.
      const compare = el(
        "select",
        { onchange: (e) => showRevision(rv, e.target.value) },
        el("option", { value: "" }, "the revision before"),
        // Only the listed (newest) revisions.
        o.revisions
          .filter((x) => x.resourceVersion !== rv)
          .map((x) =>
            el(
              "option",
              { value: x.resourceVersion, selected: x.resourceVersion === base },
              `${new Date(x.observedAt).toLocaleString()} · ${x.resourceVersion}`,
            ),
          ),
      );
      fill(
        revBox,
        el("h2", {}, `Revision ${r.resourceVersion}`, el("span", { class: "muted" }, ` observed ${ago(r.observedAt)}`)),
        el("div", { class: "controls" }, el("label", {}, "Compared with", compare)),
        r.diff
          ? diffPre(r.diff)
          : el("p", { class: "muted" }, r.previous ? "No change besides metadata." : "The first stored revision."),
        el("details", {}, el("summary", {}, "Full YAML of this revision"), el("pre", {}, r.yaml)),
      );
    } catch (e) {
      fill(revBox, el("p", { class: "error" }, e.message));
    }
  };
  // The object as it was at a time: the stored revision then, and what
  // changed since.
  const asOf = el(
    "form",
    {
      class: "inline",
      onsubmit: async (e) => {
        e.preventDefault();
        const v = e.target.elements.t.value;
        if (!v) return;
        fill(revBox, el("p", { class: "muted" }, "Loading…"));
        try {
          const r = await api(
            `/api/objects/${encodeURIComponent(uid)}/at?t=${encodeURIComponent(new Date(v).toISOString())}`,
          );
          fill(
            revBox,
            el(
              "h2",
              {},
              `As of ${new Date(v).toLocaleString()}: revision ${r.resourceVersion}`,
              el("span", { class: "muted" }, ` observed ${ago(r.observedAt)}`),
            ),
            el(
              "h3",
              {},
              r.deletedAt
                ? `What changed until it was deleted (${new Date(r.deletedAt).toLocaleString()})`
                : "What changed since then",
            ),
            r.diff ? diffPre(r.diff) : el("p", { class: "muted" }, "Nothing besides metadata."),
            el("details", {}, el("summary", {}, "Full YAML then"), el("pre", {}, r.yaml)),
          );
        } catch (err) {
          fill(revBox, el("p", { class: "error" }, err.message));
        }
        revBox.scrollIntoView();
      },
    },
    el("label", {}, "As of", el("input", { type: "datetime-local", name: "t", title: "Local time" })),
    el("button", { type: "submit" }, "Show"),
  );
  show(
    el("h1", {}, `${o.kind} ${o.namespace ? o.namespace + "/" : ""}${o.name}`),
    el(
      "dl",
      { class: "meta" },
      el("dt", {}, "Resource"),
      el(
        "dd",
        {},
        el("a", { href: hashFor("objects", [], new URLSearchParams({ resource: o.resource })) }, o.resource),
        " ",
        el("span", { class: "muted" }, o.apiVersion),
      ),
      o.namespace
        ? [
            el("dt", {}, "Namespace"),
            el(
              "dd",
              {},
              el("a", { href: hashFor("objects", [], new URLSearchParams({ namespace: o.namespace })) }, o.namespace),
            ),
          ]
        : null,
      el("dt", {}, "UID"),
      el("dd", { class: "mono" }, o.uid),
      o.createdAt ? [el("dt", {}, "Created"), el("dd", { title: o.createdAt }, ago(o.createdAt))] : null,
      el("dt", {}, "First seen"),
      el("dd", { title: o.firstSeen }, ago(o.firstSeen)),
      el("dt", {}, "Changed"),
      el("dd", { title: o.updatedAt }, ago(o.updatedAt)),
      o.deletedAt ? [el("dt", {}, "Deleted"), el("dd", { title: o.deletedAt }, ago(o.deletedAt))] : null,
    ),
    nodeBox ? [el("h2", {}, "Node"), nodeBox] : null,
    podsBox,
    rolloutBox,
    el("details", { class: "commands" }, el("summary", {}, "kubectl commands"), commands),
    el("h2", {}, `Findings (${o.findings.length})`),
    o.findings.length
      ? localTable(
          [
            {
              key: "level",
              label: "Level",
              value: (f) => f.level,
              sortValue: (f) => LEVEL_RANK[f.level],
              cell: (f) => el("td", {}, levelSpan(f.level)),
            },
            { key: "check", label: "Check", value: (f) => f.check, cls: "nowrap" },
            {
              key: "message",
              label: "Message",
              value: (f) => f.message,
              cell: (f) =>
                el(
                  "td",
                  { class: "msg" },
                  f.message,
                  el("div", { class: "small" }, changesBefore(f), f.resolved ? null : [" · ", ruleLink(f)]),
                ),
            },
            { key: "firstSeen", label: "First seen", value: (f) => f.firstSeen, cell: (f) => timeCell(f.firstSeen) },
            { key: "resolved", label: "Resolved", value: (f) => f.resolved || "", cell: (f) => timeCell(f.resolved) },
          ],
          findingRows,
          "level",
        )
      : el("p", { class: "muted" }, "None recorded."),
    el("h2", {}, "Related objects"),
    relatedBox,
    el("h2", {}, "Timeline"),
    timelineBox,
    el("h2", {}, `Revisions (${o.revisionCount})`),
    o.revisions.length ? el("div", { class: "controls" }, asOf) : null,
    o.revisionCount > o.revisions.length
      ? el("p", { class: "muted" }, `The newest ${o.revisions.length} of ${o.revisionCount}.`)
      : null,
    o.revisions.length
      ? el(
          "select",
          { size: Math.min(o.revisions.length, 8), class: "revisions", onchange: (e) => showRevision(e.target.value) },
          o.revisions.map((r, i) =>
            el(
              "option",
              { value: r.resourceVersion, title: r.observedAt },
              `${new Date(r.observedAt).toLocaleString()} · ${ago(r.observedAt)} · resourceVersion ${r.resourceVersion}${i === o.revisions.length - 1 && o.revisionCount === o.revisions.length ? " (first stored)" : ""}`,
            ),
          ),
        )
      : el(
          "p",
          { class: "muted" },
          "None stored: the type is in --no-revisions-for, or they are older than --retention.",
        ),
    revBox,
    el("h2", {}, "Current object"),
    el("pre", {}, o.yaml),
  );
  renderTimeline();
}

// --- main ---

// staleAfter: without a stored change for this long, konmon run is
// probably not running (or the cluster is very quiet).
const staleAfter = 15 * 60000;

async function refreshSummary() {
  try {
    const s = await api("/api/summary");
    const banner = document.getElementById("stale");
    // A sign of life: a stored change, or an evaluation (it updates the
    // open findings).
    const last = [s.lastWrite, s.lastSeen]
      .filter(Boolean)
      .map(Date.parse)
      .reduce((a, b) => Math.max(a, b), 0);
    const age = last ? Date.parse(s.now) - last : 0;
    if (age > staleAfter) {
      banner.hidden = false;
      fill(
        banner,
        `konmon run stored nothing since ${new Date(last).toLocaleString()} (${ago(new Date(last).toISOString(), s.now)}): is it running? The data may be old. (In a quiet cluster without findings this can be normal.)`,
      );
    } else {
      banner.hidden = true;
    }
    const levels = LEVELS.filter((l) => s.levels[l]).map((l) =>
      el(
        "a",
        {
          class: `level level-${l}`,
          href: hashFor("findings", [], new URLSearchParams({ level: "all" })),
          title: "Open findings",
        },
        `${s.levels[l]} ${l}`,
      ),
    );
    document
      .getElementById("summary")
      .replaceChildren(
        el("span", { class: "badges" }, levels.length ? levels : el("span", {}, "no open findings")),
        ` · ${s.objects} objects of ${s.types} types`,
        s.lastSeen ? ` · last evaluation ${ago(s.lastSeen, s.now)}` : "",
        el("span", { title: s.version }, ` · ${s.db}`),
      );
  } catch (e) {
    document.getElementById("summary").replaceChildren(el("span", { class: "error" }, e.message));
  }
}

// The namespace scope: the namespace of the last page which has a
// namespace filter. The nav links carry it to the other such pages, so a
// namespace picked on Pods stays on Events and Changes.
const scopedViews = new Set(["findings", "pods", "events", "changes", "resources", "volumes", "objects"]);
let scope = "";

function updateScope(view, params) {
  if (scopedViews.has(view)) scope = params.get("namespace") || "";
  for (const a of document.querySelectorAll("nav a")) {
    const v = a.dataset.nav;
    a.href = hashFor(v, [], new URLSearchParams(scope && scopedViews.has(v) ? { namespace: scope } : {}));
  }
  const chip = document.getElementById("scope");
  chip.hidden = !scope;
  fill(
    chip,
    scope
      ? [
          "namespace ",
          el("strong", {}, scope),
          el(
            "button",
            {
              title: "Show all namespaces",
              onclick: () => {
                scope = "";
                const r = parseHash();
                if (scopedViews.has(r.view) && r.params.get("namespace")) {
                  r.params.delete("namespace");
                  location.hash = hashFor(r.view, r.args, r.params);
                } else updateScope(r.view, r.params);
              },
            },
            "×",
          ),
        ]
      : [],
  );
}

let routing = 0;
async function route() {
  const id = ++routing;
  try {
    const { view, args, params } = parseHash();
    for (const a of document.querySelectorAll("nav a"))
      a.classList.toggle("active", a.dataset.nav === view || (view === "object" && a.dataset.nav === "objects"));
    updateScope(view, params);
    if (view === "objects") await viewObjects(params);
    else if (view === "changes") await viewChanges(params);
    else if (view === "resources") await viewResources(params);
    else if (view === "volumes") await viewVolumes(params);
    else if (view === "namespaces") await viewNamespaces(params);
    else if (view === "pods") await viewPods(params);
    else if (view === "nodes") await viewNodes(params);
    else if (view === "overview") await viewOverview();
    else if (view === "events") await viewEvents(params);
    else if (view === "images") await viewImages(params);
    else if (view === "types") await viewTypes(params);
    else if (view === "object") await viewObject(args, params);
    else if (view === "findings") await viewFindings(params);
    else show(el("p", { class: "error" }, `No page ${view}.`));
  } catch (e) {
    if (id === routing) show(el("p", { class: "error" }, e.message));
  }
}

window.addEventListener("hashchange", route);

// Auto-refresh: every 30 s the page is loaded again, keeping the URL (its
// filters) and the scroll position; not while the tab is hidden or a time
// in the past is shown, and not on object pages (open diffs would close).
const autoRefresh = document.getElementById("autorefresh");
try {
  autoRefresh.checked = localStorage.getItem("konmon-autorefresh") === "1";
} catch {
  // No storage (a private window): off.
}
autoRefresh.addEventListener("change", () => {
  try {
    localStorage.setItem("konmon-autorefresh", autoRefresh.checked ? "1" : "0");
  } catch {
    // Not remembered.
  }
});

// busy: the user works on the page: types in a field, or opened
// something (an ignore rule, a diff, more rows) which a refresh would
// close.
function busy() {
  const a = document.activeElement;
  if (a && main().contains(a) && a.matches("input, select, textarea")) return true;
  return !!main().querySelector("details[open], tr.diff-row, .rules, [data-more]");
}

setInterval(async () => {
  if (!autoRefresh.checked || document.hidden || busy()) return;
  const { view, params } = parseHash();
  if (view === "object" || params.get("at") || params.get("until")) return;
  const hash = location.hash,
    y = window.scrollY;
  await route();
  // Not if another page was opened meanwhile.
  if (location.hash === hash) window.scrollTo(0, y);
}, 30000);
// "/" jumps to the search box of the page, as on many sites.
window.addEventListener("keydown", (e) => {
  if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey) return;
  const t = e.target;
  if (t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement) return;
  const box = main().querySelector('input[type="search"]');
  if (box) {
    e.preventDefault();
    box.focus();
    box.select();
  }
});
route();
refreshSummary();
setInterval(refreshSummary, 30000);
