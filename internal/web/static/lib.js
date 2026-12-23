// konmon web UI: plain JavaScript, no build step. All data is inserted as
// text (never as HTML), so object content cannot inject markup.
"use strict";

const LEVELS = ["CRIT", "UNKNOWN", "WARN", "GUESS", "INFO"];
const LEVEL_RANK = { CRIT: 0, UNKNOWN: 1, WARN: 2, GUESS: 3, INFO: 4 };

// levelShown: whether the level filter min ("all", "WARN": WARN and above
// with GUESS, "CRIT": CRIT and UNKNOWN) shows a finding of level.
function levelShown(level, min) {
  if (min === "all") return true;
  const limit = min === "CRIT" ? LEVEL_RANK.UNKNOWN : LEVEL_RANK.GUESS;
  return LEVEL_RANK[level] <= limit;
}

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
  // Like kubectl: from 8 days on the hours are noise.
  else if (abs < 8 * 86400)
    v = `${Math.floor(abs / 86400)}d${Math.floor((abs % 86400) / 3600) ? Math.floor((abs % 86400) / 3600) + "h" : ""}`;
  else v = `${Math.floor(abs / 86400)}d`;
  return s >= 0 ? `${v} ago` : `in ${v}`;
}

function timeCell(t, now) {
  if (!t) return el("td", { class: "nowrap" });
  const iso = new Date(t).toISOString();
  return el("td", { class: "nowrap", title: iso, "data-csv": iso }, ago(t, now));
}

function levelSpan(level) {
  return el("span", { class: `level level-${level}` }, level);
}

// namespaceCell links a namespace to its page ("" stays empty: the
// cluster-scoped objects have none).
function namespaceCell(ns) {
  return el(
    "td",
    { class: "nowrap" },
    ns ? el("a", { href: hashFor("namespace", [ns], new URLSearchParams()) }, ns) : "",
  );
}

function objectLink(uid, text) {
  return uid ? el("a", { href: hashFor("object", [uid], new URLSearchParams()) }, text) : text;
}

// --- tables ---

// narrow: a phone (the width where style.css changes the layout).
function narrow() {
  return window.matchMedia("(max-width: 600px)").matches;
}

// renderTable returns a table of rows. columns: {key, label, value(row)
// for sorting and search, cell(row) -> td (optional), cls}. The sort is
// kept in params (sort, dir); onSort(key, dir) is called on a click.
// opts.cards: on a phone each row is a card, each cell under its column's
// name (data-label), sorted with a select instead of the header.
function renderTable(columns, rows, params, onSort, opts = {}) {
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
          scope: "col",
          "aria-sort": c.key === sortKey ? (dir < 0 ? "descending" : "ascending") : null,
        },
        // A button: sortable with the keyboard too.
        el(
          "button",
          {
            type: "button",
            class: "sort",
            title: "Sort",
            "data-key": c.key,
            "aria-label": c.label ? null : `Sort by ${c.key}`,
            onclick: (e) => {
              // The table is drawn anew (maybe after a fetch): the keyboard
              // stays on the header, of this table.
              if (e.detail === 0) {
                const tables = [...main().querySelectorAll("table")];
                sortFocus = { key: c.key, table: tables.indexOf(e.target.closest("table")), until: Date.now() + 5000 };
              }
              onSort(c.key, c.key === sortKey && dir > 0 ? "desc" : "asc");
              restoreSortFocus();
            },
          },
          c.label,
        ),
      ),
    ),
  );
  const body = el("tbody", {});
  const max = 2000;
  for (const r of rows.slice(0, max)) {
    const tr = el("tr", { class: r._class || "" });
    for (const c of columns) {
      const td = c.cell ? c.cell(r) : el("td", { class: c.cls || "" }, c.value(r) ?? "");
      if (opts.cards && c.label) td.dataset.label = c.label;
      tr.append(td);
    }
    body.append(tr);
  }
  const table = el(
    "div",
    { class: "table-wrap" },
    opts.cards ? cardSort(columns, sortKey, dir, onSort) : null,
    el("table", { class: opts.cards ? "cards-narrow" : null }, el("thead", {}, head), body),
  );
  if (rows.length > max)
    table.append(el("p", { class: "muted" }, `Showing ${max} of ${rows.length} rows: filter to see the others.`));
  // Not for a few rows: nothing to take away.
  if (rows.length > 3)
    table.append(
      el(
        "button",
        {
          type: "button",
          class: "csv",
          title: "Download these rows (all of them, as sorted) as CSV",
          onclick: (e) => {
            // Several tables on a page: numbered.
            const i = [...document.querySelectorAll("button.csv")].indexOf(e.target);
            saveFile(toCSV(columns, rows), `konmon-${parseHash().view}${i > 0 ? "-" + (i + 1) : ""}.csv`, "text/csv");
          },
        },
        "CSV",
      ),
    );
  return table;
}

// cardSort is the sort of a table shown as cards (style.css shows it on a
// phone only, where the header is hidden).
function cardSort(columns, sortKey, dir, onSort) {
  // "as listed" only while nothing is sorted: it cannot undo a sort.
  const options = sortKey ? [] : [["", "as listed"]];
  for (const c of columns) {
    if (!c.label) continue;
    options.push([`${c.key}:asc`, `${c.label} ↑`], [`${c.key}:desc`, `${c.label} ↓`]);
  }
  return el(
    "label",
    { class: "card-sort" },
    "Sort",
    select("cardsort", sortKey ? `${sortKey}:${dir < 0 ? "desc" : "asc"}` : "", options, (v) => {
      const [key, d] = v.split(":");
      if (key) onSort(key, d);
    }),
  );
}

// activeFilters: how many parameters of the URL filter (not the sort).
function activeFilters(params) {
  // until belongs to from (one time window); group is a view, no filter.
  return [...params].filter(([k, v]) => v && !["sort", "dir", "until", "group"].includes(k)).length;
}

// filterBox holds the filters of a list page. On a phone they fill the
// first screen: there they are folded, unless one is set or they were
// opened. active: how many filters are set.
const filtersOpen = new Set();
function filterBox(controls, active) {
  const view = parseHash().view;
  const open = !narrow() || active > 0 || filtersOpen.has(view);
  return el(
    "details",
    {
      class: "filters",
      open,
      // Only what the user did (toggle also fires for the open above).
      ontoggle: (e) => {
        if (e.target.open === open) return;
        e.target.open ? filtersOpen.add(view) : filtersOpen.delete(view);
      },
    },
    el("summary", {}, active ? `Filters (${active} set)` : "Filters"),
    controls,
  );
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
    "aria-label": placeholder,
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

// sortFocus: the header sorted with the keyboard, to focus again once
// its table is drawn anew.
let sortFocus = null;
function restoreSortFocus() {
  if (!sortFocus) return;
  if (Date.now() > sortFocus.until) return (sortFocus = null);
  const table = main().querySelectorAll("table")[sortFocus.table];
  const b = table?.querySelector(`th button.sort[data-key="${CSS.escape(sortFocus.key)}"]`);
  // Not yet drawn (a fetch runs): show() tries again.
  if (b && b.isConnected && b !== document.activeElement) {
    b.focus();
    sortFocus = null;
  }
}

function show(...nodes) {
  fill(main(), ...nodes);
  restoreSortFocus();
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

// --- charts ---

const SVG_NS = "http://www.w3.org/2000/svg";

// svgEl creates an SVG element with attributes (no style attributes: the
// CSP allows only the stylesheet).
function svgEl(tag, attrs, ...children) {
  const e = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) if (v !== undefined && v !== null) e.setAttribute(k, String(v));
  for (const c of children.flat())
    if (c !== null && c !== undefined) e.append(c instanceof Node ? c : document.createTextNode(String(c)));
  return e;
}

// shortTime is a time for an axis: day and minute.
function shortTime(t) {
  return new Date(t).toLocaleString([], { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

// volumeChart draws the used bytes of a volume over the samples of the
// last 3 days, with its capacity; a PVC recreated under the same name
// starts a new line.
function volumeChart(namespace, pvc, title = "Used") {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/volumes/series?namespace=${encodeURIComponent(namespace)}&pvc=${encodeURIComponent(pvc)}`)
    .then((points) => {
      // One line per volume (a new PVC with the name: a new line).
      const seriesOf = (field, name) => {
        const series = [];
        for (const p of points) {
          if (p[field] === undefined) continue;
          if (!series.length || series[series.length - 1].uid !== p.uid) {
            series.push({ uid: p.uid, name: series.length ? "" : name, cls: "series-a", points: [] });
          }
          series[series.length - 1].points.push([Date.parse(p.at), p[field]]);
        }
        return series;
      };
      const series = seriesOf("usedBytes", "used");
      // The capacity of the newest sample which has one.
      const capacity = points.findLast((p) => p.capacityBytes !== undefined)?.capacityBytes;
      // Inodes, when the kubelet reports them: full of inodes with space left.
      const inodes = seriesOf("inodesUsed", "inodes used");
      const inodeTotal = points.findLast((p) => p.inodes !== undefined)?.inodes;
      fill(
        box,
        lineChart({
          title: series.length ? title : `${title}: no samples in the last 3 days`,
          format: bytes,
          series,
          marks: capacity ? [{ value: capacity, label: "capacity", cls: "mark-limit" }] : [],
          width: 420,
        }),
        inodes.length
          ? lineChart({
              // Scaled to the used ones (a few thousand of a million would
              // be a flat line); the total in the title, as a line only
              // when it is near.
              title: `Inodes used${inodeTotal ? ` (of ${count(inodeTotal)})` : ""}`,
              format: count,
              series: inodes,
              marks:
                inodeTotal && Math.max(...inodes.flatMap((s) => s.points.map((p) => p[1]))) >= 0.2 * inodeTotal
                  ? [{ value: inodeTotal, label: "inodes", cls: "mark-limit" }]
                  : [],
              width: 420,
            })
          : null,
      );
    })
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// sparkline: a tiny line of values (-1: no data, a gap) over the window,
// with the request as a dashed line when it is in reach: the trend at a
// glance.
function sparkline(values, request, what) {
  const width = 84,
    height = 16;
  const known = values.filter((v) => v >= 0);
  if (known.length < 2) return null;
  const peak = Math.max(...known);
  // The request only when it is near enough to see both.
  const showRequest = request > 0 && request < peak * 3;
  const top = Math.max(peak, showRequest ? request : 0) || 1;
  const x = (i) => (i / (values.length - 1)) * width;
  const y = (v) => height - 1 - (v / top) * (height - 2);
  const svg = svgEl("svg", {
    class: "spark",
    viewBox: `0 0 ${width} ${height}`,
    width: String(width),
    height: String(height),
    role: "img",
    "aria-label": `${what} over the window (${what === "CPU" ? "average" : "highest"} per step), up to ${what === "CPU" ? cores(peak) : bytes(peak)}`,
  });
  if (showRequest)
    svg.append(
      svgEl("line", {
        x1: "0",
        x2: String(width),
        y1: String(y(request)),
        y2: String(y(request)),
        class: "mark-request",
      }),
    );
  let d = "";
  values.forEach((v, i) => {
    if (v < 0) return;
    d += `${d && values[i - 1] >= 0 ? "L" : "M"}${x(i).toFixed(1)},${y(v).toFixed(1)}`;
  });
  svg.append(svgEl("path", { d, class: "spark-line" }));
  return el("div", {}, svg);
}

// count: a number short, like 1.2M or 3.4k.
function count(v) {
  return v >= 999500 ? `${+(v / 1e6).toFixed(1)}M` : v >= 1000 ? `${+(v / 1e3).toFixed(1)}k` : String(Math.round(v));
}

// lineChart draws series of [time ms, value] points as lines from 0 up,
// broken where more than gap ms lie between two points (no data is no
// line), with marks: horizontal lines like a request or a limit.
function lineChart({ title, series, marks = [], format, width = 360, height = 120, gap = 90 * 60000, onClick }) {
  const points = series.flatMap((s) => s.points);
  if (points.length === 0) return el("p", { class: "muted" }, `${title}: no data`);
  const left = 56,
    right = 8,
    top = 16,
    bottom = 18;
  const xs = points.map((p) => p[0]);
  let xmin = Math.min(...xs),
    xmax = Math.max(...xs);
  if (xmax === xmin) xmax = xmin + 3600000;
  const top0 = Math.max(...points.map((p) => p[1]), ...marks.map((m) => m.value));
  const ymax = top0 * 1.1 || 1;
  const x = (t) => left + ((t - xmin) / (xmax - xmin)) * (width - left - right);
  const y = (v) => height - bottom - (v / ymax) * (height - top - bottom);
  const svg = svgEl("svg", {
    class: "chart",
    width,
    height,
    viewBox: `0 0 ${width} ${height}`,
    role: "img",
    "aria-label": `${title}: up to ${format(top0)}, ${shortTime(xmin)} to ${shortTime(xmax)}`,
  });
  svg.append(
    svgEl("text", { x: left, y: 11, class: "chart-title" }, title),
    svgEl("line", { x1: left, y1: height - bottom, x2: width - right, y2: height - bottom, class: "axis" }),
    svgEl("text", { x: left - 4, y: y(0), class: "label end" }, format(0)),
    top0 > 0 ? svgEl("text", { x: left - 4, y: y(top0) + 4, class: "label end" }, format(top0)) : null,
    svgEl("text", { x: left, y: height - 4, class: "label" }, shortTime(xmin)),
    svgEl("text", { x: width - right, y: height - 4, class: "label end" }, shortTime(xmax)),
  );
  // One label for marks of the same value (a request equal to the limit).
  const merged = [];
  for (const m of marks) {
    const same = merged.find((x) => x.value === m.value);
    if (same) same.label += " = " + m.label;
    else merged.push({ ...m });
  }
  for (const m of merged) {
    svg.append(
      svgEl("line", { x1: left, y1: y(m.value), x2: width - right, y2: y(m.value), class: `mark ${m.cls}` }),
      svgEl(
        "text",
        { x: width - right, y: y(m.value) - 2, class: `label end ${m.cls}` },
        `${m.label} ${format(m.value)}`,
      ),
    );
  }
  for (const s of series) {
    let segment = [];
    const flush = () => {
      if (segment.length === 1)
        svg.append(svgEl("circle", { cx: segment[0][0], cy: segment[0][1], r: 1.5, class: s.cls }));
      else if (segment.length > 1)
        svg.append(svgEl("polyline", { points: segment.map((p) => p.join(",")).join(" "), class: s.cls }));
      segment = [];
    };
    let last = null;
    for (const [t, v] of s.points) {
      if (last !== null && t - last > gap) flush();
      segment.push([x(t).toFixed(1), y(v).toFixed(1)]);
      last = t;
    }
    flush();
  }
  if (onClick) {
    // A click picks the time under the pointer.
    svg.classList.add("clickable");
    svg.addEventListener("click", (e) => {
      const r = svg.getBoundingClientRect();
      const px = ((e.clientX - r.left) / r.width) * width;
      if (px < left || px > width - right) return;
      onClick(xmin + ((px - left) / (width - left - right)) * (xmax - xmin));
    });
  }
  const legend = el(
    "div",
    { class: "legend" },
    series.filter((s) => s.name).map((s) => el("span", { class: `key ${s.cls}` }, s.name)),
  );
  return el("div", { class: "chart-box" }, svg, legend);
}

// toCSV: the rows as the table shows them (the text of each cell; times
// as ISO), RFC 4180 quoted; a cell a spreadsheet would run as a formula
// (= + - @) starts with '.
function toCSV(columns, rows) {
  const quote = (v) => {
    let s = String(v ?? "");
    // A plain number stays a number.
    if (/^[=+\-@\t\r]/.test(s) && !/^-?\d+(\.\d+)?$/.test(s)) s = "'" + s;
    return /[",\n\r]/.test(s) ? `"${s.replaceAll('"', '""')}"` : s;
  };
  const text = (c, r) => {
    if (!c.cell) return c.value(r);
    const td = c.cell(r);
    // Lines after the first are separated by " · ", not the first.
    return td.dataset.csv ?? cellText(td).trim().replace(/^· /, "");
  };
  return (
    [columns.map((c) => quote(c.label)), ...rows.map((r) => columns.map((c) => quote(text(c, r))))]
      .map((line) => line.join(","))
      .join("\r\n") + "\r\n"
  );
}

// cellText: the text of a node, its lines (div, p) separated by " · ".
function cellText(node) {
  return [...node.childNodes]
    .map((n) =>
      n.nodeType === Node.TEXT_NODE ? n.textContent : (/^(DIV|P)$/.test(n.tagName) ? " · " : "") + cellText(n),
    )
    .join("");
}

// saveFile downloads text as a file.
function saveFile(text, filename, type) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = el("a", { href: url, download: filename });
  document.body.append(a);
  a.click();
  a.remove();
  // Later: some browsers start the download after the click returns.
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// parseDuration: a Go duration of hours, minutes and seconds ("1h",
// "1h30m", "90s") in milliseconds; null if it is none.
function parseDuration(d) {
  if (!/^(\d+(h|m|s))+$/.test(d || "")) return null;
  const units = { h: 3600000, m: 60000, s: 1000 };
  let ms = 0;
  for (const [, n, u] of d.matchAll(/(\d+)([hms])/g)) ms += Number(n) * units[u];
  return ms;
}

// stableLink: a button which copies a link to this page with the window
// as absolute times (from/until instead of since=1h): who opens it later
// sees the same window.
function stableLink(params, defaultSince) {
  // The window shown: as of drawing the page, not of the click.
  const shownAt = Date.now();
  return el(
    "button",
    {
      type: "button",
      class: "small",
      title:
        "Copy a link to this window with absolute times, for others: they open it in their konmon web (on the same port) or konmon run --web-listen with the same database",
      onclick: async (e) => {
        const p = new URLSearchParams(params);
        if (!p.get("from")) {
          const span = parseDuration(p.get("since") || defaultSince);
          if (span === null) return window.alert(`The window ${p.get("since")} is not a duration like 1h or 90m.`);
          p.set("from", new Date(shownAt - span).toISOString());
        }
        // Without until the window grows with the time.
        if (!p.get("until")) p.set("until", new Date(shownAt).toISOString());
        p.delete("since");
        const { view, args } = parseHash();
        const url = location.origin + location.pathname + hashFor(view, args, p);
        try {
          await navigator.clipboard.writeText(url);
          e.target.textContent = "link copied";
        } catch {
          window.prompt("Copy:", url);
        }
      },
    },
    "link for others",
  );
}

// namespaceInput: a text input for a namespace ("" all) with the stored
// namespaces as suggestions (loaded once).
let namespaceNames = null;
function namespaceInput(value, onchange) {
  const list = el("datalist", { id: "namespace-names" });
  const fillList = (names) =>
    fill(
      list,
      names.map((n) => el("option", { value: n })),
    );
  if (namespaceNames) fillList(namespaceNames);
  else
    api("/api/namespaces")
      .then((rows) => {
        namespaceNames = rows
          .map((r) => r.namespace)
          .filter(Boolean)
          .sort();
        fillList(namespaceNames);
      })
      .catch(() => {
        // Only suggestions: typing works without.
      });
  return [
    el("input", {
      type: "text",
      value,
      placeholder: "all",
      list: "namespace-names",
      "aria-label": "Namespace",
      onchange: (e) => onchange(e.target.value.trim()),
    }),
    list,
  ];
}

// quotaTable: the resources of a ResourceQuota, used against hard;
// marked at 90%, more at 100% or above (nothing more of it may be
// created or requested).
function quotaTable(q) {
  return localTable(
    [
      { key: "resource", label: "Resource", value: (i) => i.resource, cls: "nowrap" },
      {
        key: "percent",
        label: "Used of hard",
        // Over first, then the fullest.
        value: (i) => `${i.used || "?"} / ${i.hard || "?"}`,
        sortValue: (i) => (i.over ? 1e9 : i.percent),
        cell: (i) =>
          el(
            "td",
            { class: "nowrap" + (i.over || i.percent >= 100 ? " level-CRIT" : i.percent >= 90 ? " level-WARN" : "") },
            i.percent >= 0
              ? el("meter", { min: "0", max: "100", high: "90", optimum: "0", value: String(Math.min(i.percent, 100)) })
              : null,
            ` ${i.used || "?"} / ${i.hard || "?"}`,
            i.over
              ? " (over)"
              : i.percent >= 0
                ? ` (${Math.round(i.percent)}%)`
                : i.hard === "0"
                  ? " (none allowed)"
                  : "",
            i.spec ? el("span", { class: "muted" }, ` · spec ${i.spec}, not enforced yet`) : null,
          ),
      },
    ],
    q.items,
    "percent",
    "desc",
  );
}

// logsOn: whether the UI can show the logs of Pods (konmon web --logs,
// konmon run --web-logs); asked once, it does not change while running.
let logsOnce = null;
function logsOn() {
  logsOnce ??= api("/api/summary").then(
    (s) => !!s.logs,
    () => {
      // Ask again next time.
      logsOnce = null;
      return false;
    },
  );
  return logsOnce;
}

// crashLogsOn: whether the UI shows the stored crash logs (konmon run
// --store-crash-logs; in konmon run with --web-logs), like logsOn.
let crashLogsOnce = null;
function crashLogsOn() {
  crashLogsOnce ??= api("/api/summary").then(
    (s) => !!s.crashLogs,
    () => {
      crashLogsOnce = null;
      return false;
    },
  );
  return crashLogsOnce;
}

// logsHash: the Pod page with its logs open, of a container (none: the
// one which failed, else the first), of the previous instance.
function logsHash(uid, container, previous) {
  const p = new URLSearchParams({ logs: container || "" });
  if (previous) p.set("previous", "1");
  return hashFor("object", [uid], p);
}

// logsLink: " · logs", a link to the logs of the container of an open
// finding about a Pod's container which ran: restarts (crash loops too:
// its previous instance, which ended), memory near the limit (the current
// one); null for others or when logs are off (on: the result of
// logsOn()). The waiting reasons of pod-container-waiting (image pull,
// config errors) mean the container never started: no logs.
function logsLink(f, on) {
  if (!on || f.resolved || f.resource !== "pods" || !f.container) return null;
  const restarted = f.check === "pod-container-restarts";
  if (!restarted && f.check !== "container-memory-near-limit") return null;
  return [" · ", el("a", { href: logsHash(f.uid, f.container, restarted) }, "logs")];
}
