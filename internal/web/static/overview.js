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
