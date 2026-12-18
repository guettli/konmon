"use strict";

// --- one namespace ---

const nsWindows = [
  ["1h", "the last hour"],
  ["6h", "the last 6 hours"],
  ["24h", "the last day"],
  ["168h", "the last 7 days"],
];

// viewNamespace: one screen per namespace for an incident: what is wrong
// now, what opened, restarted and changed in the window (since=).
async function viewNamespace(args, params) {
  const token = routing;
  const ns = args[0] || "";
  if (!ns) {
    show(el("p", { class: "error" }, "No namespace: pick one on the Namespaces page."));
    return;
  }
  // Only the windows offered: the server and this page count the same.
  const since = nsWindows.some(([k]) => k === params.get("since")) ? params.get("since") : "1h";
  const enc = encodeURIComponent(ns);
  // A failing part shows its error in its section, the rest still shows.
  const got = (p) => p.catch((e) => ({ error: e.message }));
  const [findings, pods, events, changes, volumes, quotas] = await Promise.all([
    got(api("/api/findings")),
    got(api(`/api/pods?namespace=${enc}`)),
    // Not the changes of objects: they have their own section.
    got(api(`/api/events?namespace=${enc}&since=${since}&changes=0`)),
    got(api(`/api/changes?namespace=${enc}&since=${since}`)),
    got(api("/api/volumes")),
    got(api(`/api/quotas?namespace=${enc}`)),
  ]);
  if (token !== routing) return;
  const failed = (r) => (r.error ? el("p", { class: "error" }, r.error) : null);
  const windowMs = parseDuration(since) ?? 3600000;
  const from = Date.now() - windowMs;
  const link = (view, p, text) => el("a", { href: hashFor(view, [], new URLSearchParams(p)) }, text);
  const open = (findings.findings || []).filter(
    (f) => f.namespace === ns && !f.ignored && f.level !== "INFO" && f.level !== "GUESS",
  );
  const podList = Array.isArray(pods) ? pods : [];
  const groups = podGroups(podList, podHealthy);
  const terminated = podList.filter((p) => p.lastTerminatedAt && Date.parse(p.lastTerminatedAt) >= from);
  const vols = (volumes.volumes || []).filter((v) => v.namespace === ns);
  const section = (title, href, ...body) =>
    el("section", {}, el("h2", {}, title, href ? [" ", el("a", { href, class: "small" }, "all")] : null), ...body);
  show(
    el("h1", {}, `Namespace ${ns}`),
    el(
      "div",
      { class: "controls" },
      el(
        "label",
        {},
        "What happened in",
        select("since", since, nsWindows, (v) => setParams({ since: v }, () => route())),
      ),
      link("objects", { namespace: ns }, "objects"),
    ),
    section(
      `Open findings (${open.length})`,
      hashFor("findings", [], new URLSearchParams({ namespace: ns })),
      failed(findings) ||
        (open.length
          ? localTable(
              [
                {
                  key: "level",
                  label: "Level",
                  value: (f) => LEVEL_RANK[f.level],
                  cell: (f) => el("td", {}, levelSpan(f.level)),
                },
                { key: "check", label: "Check", value: (f) => f.check, cls: "nowrap" },
                {
                  key: "name",
                  label: "Object",
                  value: (f) => f.kind + "/" + f.name,
                  cell: (f) => el("td", { class: "wrap" }, objectLink(f.uid, `${f.kind}/${f.name}`)),
                },
                { key: "message", label: "Message", value: (f) => f.message, cls: "msg" },
                {
                  key: "firstSeen",
                  label: "First seen",
                  value: (f) => f.firstSeen,
                  cell: (f) =>
                    el(
                      "td",
                      { class: Date.parse(f.firstSeen) >= from ? "level-WARN" : "", title: f.firstSeen },
                      ago(f.firstSeen),
                      Date.parse(f.firstSeen) >= from ? " (new)" : "",
                    ),
                },
              ],
              open,
              "level",
            )
          : el("p", { class: "muted" }, "No open findings (WARN and above, not ignored).")),
    ),
    section(
      `Workloads (${groups.length})`,
      hashFor("pods", [], new URLSearchParams({ namespace: ns, group: "1" })),
      failed(pods) ||
        (groups.length
          ? localTable(
              podGroupColumns((g) => {
                location.hash = hashFor("pods", [], new URLSearchParams({ namespace: ns, owner: g.owner || "-" }));
              }).filter((c) => c.key !== "namespace"),
              groups.sort((a, b) => b.problems - a.problems || b.restarts - a.restarts),
              "",
            )
          : el("p", { class: "muted" }, "No Pods stored in this namespace.")),
      terminated.length
        ? el(
            "p",
            {},
            `${terminated.length} Pods with a container terminated in ${nsWindows.find(([k]) => k === since)?.[1] || since}: `,
            terminated.map((p, i) => [
              i ? ", " : "",
              objectLink(p.uid, p.name),
              el(
                "span",
                { class: p.lastTermination.startsWith("OOMKilled") ? "level-CRIT" : "muted" },
                ` ${p.lastTermination}`,
              ),
            ]),
          )
        : null,
    ),
    section(
      `Events (${(events.events || []).length})`,
      hashFor("events", [], new URLSearchParams({ namespace: ns, since })),
      failed(events) ||
        (events.events.length
          ? localTable(
              [
                { key: "at", label: "Time", value: (e) => e.at, cell: (e) => timeCell(e.at) },
                { key: "kind", label: "What", value: (e) => e.kind, cls: "nowrap" },
                {
                  key: "name",
                  label: "Object",
                  value: (e) => e.name,
                  cell: (e) => el("td", { class: "wrap" }, e.uid ? objectLink(e.uid, e.name) : e.name),
                },
                { key: "text", label: "What", value: (e) => e.text, cls: "msg" },
              ],
              events.events.slice(0, 100),
              "",
            )
          : el("p", { class: "muted" }, `No events in ${nsWindows.find(([k]) => k === since)[1]}.`)),
      (events.events || []).length > 100
        ? el("p", { class: "muted" }, "The newest 100; all on the Events page.")
        : null,
    ),
    section(
      `Changes (${(changes.changes || []).length}${changes.next ? "+" : ""})`,
      hashFor("changes", [], new URLSearchParams({ namespace: ns, from: new Date(from).toISOString() })),
      failed(changes) ||
        (changes.changes.length
          ? localTable(
              [
                { key: "observedAt", label: "Time", value: (c) => c.observedAt, cell: (c) => timeCell(c.observedAt) },
                {
                  key: "name",
                  label: "Object",
                  value: (c) => c.kind + "/" + c.name,
                  cell: (c) => el("td", { class: "wrap" }, objectLink(c.uid, `${c.kind}/${c.name}`)),
                },
                { key: "paths", label: "Changed fields", value: (c) => (c.paths || []).join(", "), cls: "msg" },
              ],
              changes.changes.slice(0, 100),
              "",
            )
          : el("p", { class: "muted" }, "No changes (besides status).")),
      (changes.changes || []).length > 100
        ? el("p", { class: "muted" }, "The newest 100; all on the Changes page.")
        : null,
    ),
    vols.length
      ? section(
          `Volumes (${vols.length})`,
          hashFor("volumes", [], new URLSearchParams({ namespace: ns })),
          el(
            "ul",
            {},
            vols.map((v) =>
              el(
                "li",
                {},
                objectLink(v.uid, v.pvc),
                ` ${v.requested || ""}`,
                v.freePercent !== undefined ? ` · ${Math.round(100 - v.freePercent)}% used` : "",
              ),
            ),
          ),
        )
      : null,
    // A quota near its hard limit refuses the next Pod or object.
    quotas.error
      ? section("Quotas", null, failed(quotas))
      : quotas.length
        ? section(
            `Quotas (${quotas.length})`,
            null,
            quotas.map((q) => [
              el(
                "h3",
                {},
                objectLink(q.uid, q.name),
                q.scopes?.length ? el("span", { class: "muted" }, ` counts only: ${q.scopes.join(", ")}`) : null,
              ),
              quotaTable(q),
            ]),
          )
        : null,
  );
}
