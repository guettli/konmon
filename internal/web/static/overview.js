"use strict";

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
  // An empty database: say how to fill it instead of empty cards.
  const objects = o.coverage.find((c) => c.table === "objects");
  if (!o.lastWrite && !(objects && objects.rows)) {
    // The file this UI reads: konmon run should write to it.
    const db = (await api("/api/summary").catch(() => ({}))).db || "konmon.db";
    show(
      el("h1", {}, "Overview"),
      el(
        "section",
        { class: "card" },
        el("h2", {}, "The database is empty"),
        el("p", {}, "konmon run has not stored anything in it yet. Fill it:"),
        el(
          "ul",
          {},
          el(
            "li",
            {},
            "On this machine, with your kubeconfig: ",
            el("code", {}, `konmon run --db ${db}`),
            " (in another terminal), then reload. The first objects arrive within a minute.",
          ),
          el(
            "li",
            {},
            "In a cluster: konmon run with ",
            el("code", {}, "--web-listen=127.0.0.1:8090"),
            " serves this UI on its live database, reached with ",
            el("code", {}, "kubectl -n konmon port-forward deploy/konmon 8090:8090"),
            ".",
          ),
        ),
        el("p", { class: "muted" }, "Help (?) says what each page shows."),
      ),
    );
    return;
  }
  show(
    el("h1", {}, "Overview"),
    el(
      "div",
      { class: "cards" },
      // In an incident: where things happen now, first.
      o.hot?.length
        ? card(
            "Busy namespaces (last hour)",
            "#/namespaces",
            el(
              "ul",
              { class: "plain" },
              o.hot.map((h) =>
                el(
                  "li",
                  {},
                  h.namespace
                    ? el(
                        "a",
                        { href: hashFor("namespace", [h.namespace], new URLSearchParams({ since: "1h" })) },
                        h.namespace,
                      )
                    : el("span", { class: "muted" }, "cluster-scoped"),
                  h.opened
                    ? el("span", { class: "level-WARN" }, ` ${h.opened} finding${h.opened === 1 ? "" : "s"} opened`)
                    : "",
                  h.opened && h.terminated ? "," : "",
                  h.terminated
                    ? ` ${h.terminated} Pod${h.terminated === 1 ? "" : "s"} with a container terminated`
                    : "",
                ),
              ),
            ),
          )
        : null,
      card(
        "Findings",
        "#/findings",
        el(
          "p",
          { class: "big" },
          alerting
            ? LEVELS.filter((l) => l !== "INFO" && l !== "GUESS" && o.levels[l]).map((l, i) => [
                i ? " " : "",
                el("span", { class: `level level-${l}` }, `${o.levels[l]} ${l}`),
              ])
            : "no open WARN, CRIT or UNKNOWN findings",
          o.levels.GUESS ? el("span", { class: "muted" }, ` · ${o.levels.GUESS} GUESS`) : null,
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
            "thead",
            {},
            el(
              "tr",
              {},
              el("th", {}, "Node"),
              el("th", { title: "CPU requested of allocatable" }, "CPU"),
              el("th", { title: "Memory requested of allocatable" }, "Memory"),
            ),
          ),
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
                  el("td", { class: "nowrap" }, objectLink(n.uid, n.name)),
                  shareCell(n.requestedCpu, n.allocatableCpu, cores, true),
                  shareCell(n.requestedMemory, n.allocatableMemory, bytes, true),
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
              el(
                "span",
                { class: "muted", title: v.fullAt || null },
                ` ${lowestFree(v)}${v.fullAt ? ", full " + ago(v.fullAt, o.now) : ""}`,
              ),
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
      card("Open findings over time", null, findingsChart()),
      card("Recorded data", null, coverageTable(o)),
    ),
  );
}

// findingsChart draws the open findings per level which alert over the
// last day or week; a click opens the findings open at that time.
function findingsChart() {
  const box = el("div", {});
  let drawing = 0;
  const draw = async (since) => {
    const mine = ++drawing;
    fill(box, el("p", { class: "muted" }, "Loading…"));
    try {
      const h = await api("/api/findings/history?since=" + since);
      if (mine !== drawing) return;
      const oldest = Date.parse(h.oldest);
      // Before the first data nothing is known: no line there.
      const known = h.points.filter((p) => !h.oldest || Date.parse(p.at) >= oldest);
      const series = [
        ["CRIT", "series-crit"],
        ["UNKNOWN", "series-unknown"],
        ["WARN", "series-warn"],
      ].map(([l, cls]) => ({ name: l, cls, points: known.map((p) => [Date.parse(p.at), p.levels[l] || 0]) }));
      fill(
        box,
        el(
          "div",
          { class: "controls" },
          select(
            "fsince",
            since,
            [
              ["24h", "last day"],
              ["168h", "last 7 days"],
            ],
            (v) => setParams({ fsince: v === "24h" ? null : v }, () => draw(v)),
          ),
        ),
        lineChart({
          title: "Open findings (WARN and above)",
          format: (v) => String(Math.round(v)),
          series,
          gap: 10 * 24 * 3600000,
          width: 420,
          onClick: (t) =>
            (location.hash = hashFor(
              "findings",
              [],
              new URLSearchParams({ at: new Date(t).toISOString(), level: "all" }),
            )),
        }),
        el(
          "p",
          { class: "muted" },
          "A click shows the findings open at that time. While konmon run was down its findings stayed open: flat lines there are not measured.",
        ),
      );
    } catch (err) {
      fill(box, el("p", { class: "error" }, err.message));
    }
  };
  draw(parseHash().params.get("fsince") || "24h");
  return box;
}

// coverageLabels say what a table of the database holds, and what it is
// needed for.
const coverageLabels = {
  objects: ["objects", "stored, also deleted ones"],
  revisions: ["revisions", "for diffs, changes and as-of views"],
  condition_history: ["condition changes", "for timelines and events"],
  findings: ["finding periods", "open and resolved"],
  usage: ["hours of usage", "suggestions need 24 h (Resources)"],
  volume_usage: ["hours of volume usage", "growth needs a day of samples"],
  node_boots: ["node boots", "for reboots"],
};

// coverageTable: what konmon run recorded, since when; why a page may be
// empty yet.
function coverageTable(o) {
  return [
    el(
      "table",
      { class: "compact" },
      el(
        "tbody",
        {},
        o.coverage.map((c) => {
          const [what, why] = coverageLabels[c.table] || [c.table, ""];
          return el(
            "tr",
            { title: why },
            el("td", { class: "nowrap" }, `${c.rows} ${what}`),
            el(
              "td",
              { class: "nowrap muted" },
              c.oldest ? `since ${ago(c.oldest, o.now)}` : "none yet",
              // A table which stopped getting data: konmon run cannot collect it any more.
              c.newest &&
                Date.parse(o.now) - Date.parse(c.newest) > 2 * 3600000 &&
                c.table !== "node_boots" &&
                c.table !== "objects"
                ? el("div", { class: "level-WARN" }, `the newest ${ago(c.newest, o.now)}`)
                : null,
            ),
          );
        }),
      ),
    ),
    o.dbBytes ? el("p", { class: "muted" }, `Database: ${bytes(o.dbBytes)}`) : null,
  ];
}
