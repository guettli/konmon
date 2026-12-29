"use strict";

async function viewFindings(params) {
  const since = params.get("since") || "";
  const at = params.get("at") || "";
  const token = routing;
  const qs = new URLSearchParams();
  if (at) qs.set("at", at);
  else if (since) qs.set("since", since);
  // Logs are of now: not for a time in the past.
  const [data, logs] = await Promise.all([api("/api/findings" + (qs.toString() ? "?" + qs : "")), !at && logsOn()]);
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
      if (!levelShown(f.level, minLevel)) {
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
        levelShown(f.level, minLevel),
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
      { key: "namespace", label: "Namespace", value: (f) => f.namespace, cell: (f) => namespaceCell(f.namespace) },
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
            // In a CSV only the message, not the links.
            { class: "msg", "data-csv": f.message },
            f.message,
            f.group ? el("div", { class: "muted" }, f.group) : null,
            f.evidence
              ? el(
                  "div",
                  { class: f.evidence.verdict === "likely real" ? "level-CRIT" : "muted", title: f.evidence.reason },
                  `history: ${f.evidence.verdict}`,
                )
              : null,
            f.ignored ? el("div", { class: "muted" }, "ignored: " + f.ignored) : null,
            el(
              "div",
              { class: "small" },
              changesBefore(f),
              f.resolved ? null : [" · ", ruleLink(f)],
              logsLink(f, logs),
            ),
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
              "data-csv": String(f.opened7d || 0),
              title:
                (f.opened7d || 0) >= 3
                  ? "It comes and goes (flaps): a candidate for an ignore rule or a longer forSeconds"
                  : "How often it was opened in the 7 days before",
            },
            String(f.opened7d || 0),
            f.openedAt ? openingStrip(f.openedAt, f.opened7d, Date.parse(data.at)) : null,
          ),
      },
    ];
    const controls = filterBox(
      el(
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
              ["WARN", "WARN, GUESS and above"],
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
      ),
      activeFilters(p),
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
            `The database has no data before ${new Date(data.oldest).toLocaleString()}: nothing is known about this time.`,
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
        : renderTable(columns, rows, p, (key, dir) => update({ sort: key, dir }), { cards: true }),
    );
  };
  if (token !== routing) return;
  render(params);
  // What the condition history says (like konmon triage), when it comes.
  if (at || all.every((f) => f.check !== "conditions")) return;
  try {
    const evidence = await api("/api/evidence");
    if (token !== routing) return;
    let any = false;
    for (const f of all) {
      if (evidence[f.id]) {
        f.evidence = evidence[f.id];
        any = true;
      }
    }
    // Not while the user types or has a rule open: the next render
    // shows it.
    if (any && !busy()) render(new URLSearchParams(parseHash().params));
  } catch {
    // No evidence: the findings are shown without.
  }
}

// openingStrip: the 7 days before end as a strip with a tick per hour a
// finding was opened in (n times in all): does it flap all the time, or
// did it in one burst?
function openingStrip(times, n, end) {
  const width = 70,
    height = 10,
    span = 7 * 24 * 3600000;
  const svg = svgEl("svg", {
    class: "strip",
    viewBox: `0 0 ${width} ${height}`,
    width: String(width),
    height: String(height),
    role: "img",
    "aria-label": `opened ${n} times in ${times.length} hours of the 7 days`,
  });
  svg.append(
    svgEl("line", {
      x1: "0",
      y1: String(height - 0.5),
      x2: String(width),
      y2: String(height - 0.5),
      class: "strip-base",
    }),
  );
  for (const t of times) {
    const x = Math.max(0.5, Math.min(width - 0.5, ((Date.parse(t) - (end - span)) / span) * width));
    svg.append(svgEl("line", { x1: String(x), y1: "0", x2: String(x), y2: String(height), class: "strip-tick" }));
  }
  return el("div", {}, svg);
}
