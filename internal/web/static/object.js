"use strict";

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
  const lines = text.split("\n");
  const kind = (l) =>
    l.startsWith("+") && !l.startsWith("+++") ? "add" : l.startsWith("-") && !l.startsWith("---") ? "del" : "";
  for (let i = 0; i < lines.length;) {
    const line = lines[i];
    // A run of removed lines followed by as many added ones: the pairs
    // show which part of each line changed (an image tag in a long line).
    if (kind(line) === "del") {
      let d = i;
      while (d < lines.length && kind(lines[d]) === "del") d++;
      let a = d;
      while (a < lines.length && kind(lines[a]) === "add") a++;
      const n = d - i;
      if (a - d === n) {
        for (let k = 0; k < n; k++) pre.append(changedLine(lines[i + k], lines[d + k], "del"));
        for (let k = 0; k < n; k++) pre.append(changedLine(lines[d + k], lines[i + k], "add"));
        i = a;
        continue;
      }
    }
    const cls = kind(line) || (line.startsWith("@@") ? "hunk" : "");
    pre.append(cls ? el("span", { class: cls }, line) : document.createTextNode(line + "\n"));
    i++;
  }
  return pre;
}

// changedLine shows line (of a diff, with its +/- sign) with the part
// which differs from other marked: what is the same at the start and the
// end is not.
function changedLine(line, other, cls) {
  const a = line.slice(1),
    b = other.slice(1);
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  // Not in the middle of a character (an emoji is two code units).
  const low = (s, i) => i > 0 && i < s.length && s.charCodeAt(i) >= 0xdc00 && s.charCodeAt(i) <= 0xdfff;
  if (low(a, start)) start--;
  if (low(a, a.length - end)) end--;
  // Little in common besides the indentation: the whole line changed,
  // no mark.
  const indent = a.length - a.trimStart().length;
  if (Math.max(0, start - indent) + end < 3) return el("span", { class: cls }, line);
  return el(
    "span",
    { class: cls },
    line[0] + a.slice(0, start),
    a.length - end > start ? el("mark", {}, a.slice(start, a.length - end)) : "",
    a.slice(a.length - end),
  );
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

// downloadButton saves text as a file.
function downloadButton(text, filename) {
  return el(
    "button",
    {
      onclick: () => saveFile(text, filename, "application/yaml"),
    },
    "download",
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
  // Read-only looks at a rollout: how it goes, what came before.
  if (["deployments.apps", "statefulsets.apps", "daemonsets.apps"].includes(o.resource)) {
    cmds.push(`kubectl rollout status${ns} ${ref} --timeout=10s`, `kubectl rollout history${ns} ${ref}`);
  }
  // The Pods of a CronJob run in its Jobs: list them.
  if (o.resource === "cronjobs.batch") {
    cmds.push(`kubectl get${ns} jobs --sort-by=.metadata.creationTimestamp`);
  }
  if (o.resource === "nodes") {
    cmds.push(`kubectl get pods -A --field-selector spec.nodeName=${o.name}`, `kubectl top node ${o.name}`);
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
          : el("p", { class: "muted" }, "No ReplicaSets stored for this Deployment."),
      );
    })
    .catch((err) => fill(box, el("h2", {}, "Rollouts"), el("p", { class: "error" }, err.message)));
  return box;
}

// usageCharts draws the hourly use of a container over the last 7 days:
// CPU (average and highest of each hour) and memory (highest), with the
// request and the limit.
function usageCharts(c) {
  const box = el("div", {}, el("p", { class: "muted" }, `Loading the use of ${c.container}…`));
  const q = new URLSearchParams({ namespace: c.namespace, kind: c.kind, workload: c.workload, container: c.container });
  api("/api/usage/series?" + q)
    .then((points) => {
      const marks = (req, lim) =>
        [
          req >= 0 ? { value: req, label: "request", cls: "mark-request" } : null,
          lim >= 0 ? { value: lim, label: "limit", cls: "mark-limit" } : null,
        ].filter(Boolean);
      const t = (p) => Date.parse(p.start);
      fill(
        box,
        el(
          "h3",
          {},
          `${c.kind}/${c.workload}, container ${c.container}`,
          points.length < 24 ? el("span", { class: "muted" }, ` (${points.length} h of data: not yet a trend)`) : null,
        ),
        lineChart({
          title: "CPU per Pod",
          format: cores,
          series: [
            { name: "hourly average", cls: "series-a", points: points.map((p) => [t(p), p.cpuAvg]) },
            { name: "highest", cls: "series-b", points: points.map((p) => [t(p), p.cpuMax]) },
          ],
          marks: marks(c.cpuRequestCores, c.cpuLimitCores),
        }),
        lineChart({
          title: "Memory per Pod",
          format: bytes,
          series: [{ name: "highest of the hour", cls: "series-a", points: points.map((p) => [t(p), p.memMax]) }],
          marks: marks(c.memoryRequestBytes, c.memoryLimitBytes),
        }),
      );
    })
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// workloadPods shows the Pods of a workload (by owner) or of a Service,
// PodDisruptionBudget or NetworkPolicy (by its selector), the open findings of the workload and its Pods, and
// the usage of its containers; null for other objects.
function workloadPods(o) {
  const kind = kindOfResource[o.resource];
  let query;
  if (o.deletedAt) return null;
  if (kind) query = new URLSearchParams({ namespace: o.namespace, owner: `${kind}/${o.name}` });
  else if (o.selector || o.selectsAll)
    query = new URLSearchParams({ namespace: o.namespace, selector: o.selector || "" });
  else return null;
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  Promise.all([api("/api/pods?" + query), kind ? api(`/api/usage?namespace=${encodeURIComponent(o.namespace)}`) : null])
    .then(async ([pods, usage]) => {
      const uids = [o.uid, ...pods.map((p) => p.uid)];
      const [mine, logs] = await Promise.all([
        api("/api/findings?uids=" + encodeURIComponent(uids.join(","))).then((r) => r.findings),
        logsOn(),
      ]);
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
          // A NetworkPolicy applies to them: they are not its peers.
          o.selector || o.selectsAll
            ? el(
                "span",
                { class: "muted" },
                o.resource === "networkpolicies.networking.k8s.io" ? " it applies to," : "",
                o.selector ? ` selected by ${o.selector}` : " selected by the empty selector: all of the namespace",
              )
            : null,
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
                      x.lastTerminatedAt
                        ? el("div", { class: "muted", title: x.lastTerminatedAt }, ago(x.lastTerminatedAt))
                        : null,
                    ),
                },
                { key: "node", label: "Node", value: (x) => x.node || "" },
                { key: "createdAt", label: "Age", value: (x) => x.createdAt || "", cell: (x) => timeCell(x.createdAt) },
                // The container which failed, else the first.
                logs
                  ? {
                      key: "logs",
                      label: "Logs",
                      value: () => "",
                      cell: (x) => el("td", { "data-csv": "" }, el("a", { href: logsHash(x.uid) }, "logs")),
                    }
                  : null,
              ].filter(Boolean),
              pods,
              "name",
            )
          : el("p", { class: "muted" }, "No Pods stored."),
        kind ? workloadCrashes(o, kind) : null,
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
                {
                  key: "message",
                  label: "Message",
                  value: (f) => f.message,
                  cell: (f) =>
                    el(
                      "td",
                      { class: "msg", "data-csv": f.message },
                      f.message,
                      el("div", { class: "small" }, logsLink(f, logs)?.[1]),
                    ),
                },
              ],
              mine,
              "level",
            )
          : el("p", { class: "muted" }, "No open findings."),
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
                        cell: (c) =>
                          el(
                            "td",
                            { "data-csv": c.command || "" },
                            c.command ? copyButton(c.command, "copy kubectl") : "",
                          ),
                      },
                    ].concat(
                      owners.size > 1
                        ? [{ key: "workload", label: "Workload", value: (c) => `${c.kind}/${c.workload}` }]
                        : [],
                    ),
                    containers,
                    "container",
                  )
                : el(
                    "p",
                    { class: "muted" },
                    "No usage recorded: konmon run samples the metrics API (metrics-server) every --usage-interval.",
                  ),
              containers.map((c) => usageCharts(c)),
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
  const usedByBox =
    [
      "configmaps",
      "secrets",
      "persistentvolumeclaims",
      "serviceaccounts",
      "storageclasses.storage.k8s.io",
      "priorityclasses.scheduling.k8s.io",
    ].includes(o.resource) && !o.deletedAt
      ? usedBy(uid)
      : null;
  const podsBox = workloadPods(o);
  const grantsBox = o.resource === "serviceaccounts" && !o.deletedAt ? grants(uid) : null;
  const callersBox = o.resource === "services" && !o.deletedAt ? referencedBy(uid) : null;
  const claimsBox = o.claims ? statefulVolumes(o) : null;
  const selectorsBox = (o.resource === "pods" || kindOfResource[o.resource]) && !o.deletedAt ? selectedBy(o) : null;
  const boundBox =
    ["roles.rbac.authorization.k8s.io", "clusterroles.rbac.authorization.k8s.io"].includes(o.resource) && !o.deletedAt
      ? boundBy(uid)
      : null;
  const rolloutBox = o.resource === "deployments.apps" ? rollouts(o) : null;
  const commands = kubectlCommands(o);
  const nodeBox =
    o.resource === "nodes" && !o.deletedAt ? el("div", {}, el("p", { class: "muted" }, "Loading…")) : null;
  if (nodeBox) {
    // The Pods load on their own: an error there keeps the numbers.
    const nodePodsBox = el("div", {}, el("p", { class: "muted" }, "Loading Pods…"));
    api(`/api/pods?node=${encodeURIComponent(o.name)}`)
      .then((pods) => fill(nodePodsBox, nodePods(pods)))
      .catch((err) => fill(nodePodsBox, el("p", { class: "error" }, err.message)));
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
            el("dt", {}, "Roles"),
            el("dd", {}, n.roles?.length ? n.roles.join(", ") : "none"),
            el("dt", {}, "Scheduling"),
            el(
              "dd",
              {},
              n.unschedulable ? el("span", { class: "level-WARN" }, "cordoned (unschedulable)") : "schedulable",
              n.taints?.length ? [" · taints: ", n.taints.join(", ")] : " · no taints",
            ),
            n.kubelet ? [el("dt", {}, "Kubelet"), el("dd", {}, n.kubelet)] : null,
            el("dt", {}, "Reboots"),
            el(
              "dd",
              {},
              n.reboots.length
                ? n.reboots.map((t, i) => [i ? ", " : "", el("span", { title: t }, ago(t))])
                : "none seen by konmon run",
            ),
          ),
          nodePodsBox,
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
        : el("p", { class: "muted" }, "No timeline entries of the ticked kinds."),
      rows.length > 500 ? el("p", { class: "muted" }, `The newest 500 of ${rows.length} entries.`) : null,
      o.revisionCount > o.revisions.length && o.revisions.length
        ? el(
            "p",
            { class: "muted" },
            `Revisions before ${new Date(o.revisions[o.revisions.length - 1].observedAt).toLocaleString()} are not shown.`,
          )
        : null,
    );
  };
  const revBox = el("div", { "data-no-toc": "" });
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
        el(
          "h2",
          {},
          `Revision ${r.resourceVersion}`,
          el("span", { class: "muted", title: r.observedAt }, ` observed ${ago(r.observedAt)}`),
        ),
        el("div", { class: "controls" }, el("label", {}, "Compared with", compare)),
        r.diff
          ? diffPre(r.diff)
          : el("p", { class: "muted" }, r.previous ? "No change besides metadata." : "The first stored revision."),
        el(
          "details",
          {},
          el("summary", {}, "Full YAML of this revision"),
          copyButton(r.yaml, "copy YAML"),
          " ",
          downloadButton(
            r.yaml,
            `${o.kind.toLowerCase()}-${o.namespace ? o.namespace + "-" : ""}${o.name}-${r.resourceVersion}.yaml`,
          ),
          el("pre", {}, r.yaml),
        ),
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
              el("span", { class: "muted", title: r.observedAt }, ` observed ${ago(r.observedAt)}`),
            ),
            el(
              "h3",
              {},
              r.deletedAt
                ? `What changed until it was deleted (${new Date(r.deletedAt).toLocaleString()})`
                : "What changed since then",
            ),
            r.diff ? diffPre(r.diff) : el("p", { class: "muted" }, "No change besides metadata."),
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
  const toc = el("div", { class: "toc", role: "navigation", "aria-label": "Sections" });
  show(
    el("h1", {}, `${o.kind} ${o.namespace ? o.namespace + "/" : ""}${o.name}`),
    toc,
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
              el("a", { href: hashFor("namespace", [o.namespace], new URLSearchParams()) }, o.namespace),
              " · ",
              el("a", { href: hashFor("objects", [], new URLSearchParams({ namespace: o.namespace })) }, "its objects"),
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
    o.workload ? workloadLine(o.workload) : null,
    o.pod ? podLine(o.pod) : null,
    o.serviceInfo ? serviceLine(o.serviceInfo) : null,
    o.job ? jobLine(o.job) : null,
    o.autoscaler ? autoscalerLine(o.autoscaler, o.namespace) : null,
    o.budget ? budgetLine(o.budget) : null,
    o.crd ? crdSummary(o.crd) : null,
    o.apiService ? apiServiceLine(o.apiService) : null,
    o.route ? routeSummary(o.route) : null,
    o.gateway ? gatewaySummary(o.gateway) : null,
    o.quota ? quotaSummary(o.quota) : null,
    o.webhooks ? [el("h2", {}, `Webhooks (${o.webhooks.length})`), webhookTable(o.webhooks)] : null,
    o.limits ? [el("h2", {}, `Limits (${o.limits.length})`), limitTable(o.limits)] : null,
    o.volume ? volumeLine(o.volume, o.resource) : null,
    o.service
      ? [
          el("h2", {}, "Ports"),
          el("p", { class: "muted" }, `In the ${o.service.pods} Pods the selector matches (not finished ones).`),
          servicePortTable(o.service),
        ]
      : null,
    o.ingress?.length ? [el("h2", {}, `Rules (${o.ingress.length})`), ingressTable(o.ingress)] : null,
    o.binding ? bindingSummary(o.binding, o.namespace) : null,
    o.containers?.length ? [el("h2", {}, `Containers (${o.containers.length})`), containerTable(o.containers)] : null,
    o.resource === "pods" ? [el("h2", {}, "Logs"), logBox(o, params.has("logs") ? params : null)] : null,
    o.resource === "pods" ? crashLogBox(o, params.get("crash")) : null,
    o.resource === "secrets" ? secretDataBox(o) : null,
    o.conditionsNow?.length ? [el("h2", {}, "Conditions now"), conditionsNow(o.conditionsNow)] : null,
    nodeBox ? [el("h2", {}, "Node"), nodeBox, el("h2", {}, "Drain"), drainCheck(o.name)] : null,
    podsBox,
    o.resource === "persistentvolumeclaims" && !o.deletedAt
      ? [el("h2", {}, "Volume usage (last 3 days)"), volumeChart(o.namespace, o.name, "Used")]
      : null,
    rolloutBox,
    claimsBox ? [el("h2", {}, "Volumes"), claimsBox] : null,
    selectorsBox ? [el("h2", {}, "Selected by"), selectorsBox] : null,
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
                  { class: "msg", "data-csv": f.message },
                  f.message,
                  el(
                    "div",
                    { class: "small" },
                    changesBefore(f),
                    f.resolved ? null : [" · ", ruleLink(f)],
                    logsLink(f, o.logs),
                  ),
                ),
            },
            { key: "firstSeen", label: "First seen", value: (f) => f.firstSeen, cell: (f) => timeCell(f.firstSeen) },
            { key: "resolved", label: "Resolved", value: (f) => f.resolved || "", cell: (f) => timeCell(f.resolved) },
          ],
          findingRows,
          "level",
        )
      : el("p", { class: "muted" }, "No findings recorded."),
    usedByBox ? [el("h2", {}, "Used by"), usedByBox] : null,
    grantsBox ? [el("h2", {}, "Roles bound to it"), grantsBox] : null,
    callersBox ? [el("h2", {}, "Referenced by"), callersBox] : null,
    boundBox ? [el("h2", {}, "Bound by"), boundBox] : null,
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
          "No revisions stored: the type is in --no-revisions-for, or they are older than --retention.",
        ),
    revBox,
    el(
      "h2",
      {},
      "Current object",
      " ",
      copyButton(o.yaml, "copy YAML"),
      " ",
      downloadButton(o.yaml, `${o.kind.toLowerCase()}-${o.namespace ? o.namespace + "-" : ""}${o.name}.yaml`),
    ),
    el("pre", {}, o.yaml),
  );
  tableOfContents(toc);
  renderTimeline();
  if (o.revisions.length) revisionPaths(uid);
}

// revisionPaths adds to the newest revisions in the list what each
// changed (the fields, or status only): the interesting one is found
// without opening each.
function revisionPaths(uid) {
  api(`/api/objects/${encodeURIComponent(uid)}/revisionpaths`)
    .then((list) => {
      const options = main().querySelectorAll("select.revisions option");
      const byRV = new Map(list.map((x) => [x.resourceVersion, x]));
      for (const opt of options) {
        const x = byRV.get(opt.value);
        if (!x || x.first) continue;
        const fields =
          x.paths.length > 4 ? x.paths.slice(0, 4).join(", ") + `, +${x.paths.length - 4}` : x.paths.join(", ");
        opt.textContent += !x.paths.length
          ? x.statusOnly
            ? " · metadata only"
            : " · not comparable"
          : x.statusOnly
            ? ` · status only (${fields})`
            : ` · ${fields}`;
        if (x.statusOnly) opt.classList.add("muted");
        if (x.paths.length) opt.title += "\n" + x.paths.join("\n");
      }
    })
    .catch(() => {
      // Only a help: the list works without.
    });
}

// tableOfContents fills toc with links to the h2 sections of the page;
// sections which load later (Rollouts, Pods) are added when they come.
// The links scroll: the hash of the URL is the route.
function tableOfContents(toc) {
  const page = main();
  let shown = "";
  const build = () => {
    if (!page.contains(toc)) {
      observer.disconnect();
      return;
    }
    // Not the transient ones (a selected revision, "as of").
    const heads = [...page.querySelectorAll("h2")].filter((h) => !h.closest("[data-no-toc]"));
    // The first text node: without counts loaded later or buttons.
    const names = heads.map((h) => (h.firstChild?.textContent || "").replace(/ \(.*$/, "").trim());
    if (names.join("|") === shown) return;
    shown = names.join("|");
    fill(
      toc,
      heads.map((h, i) =>
        el(
          "a",
          {
            href: location.hash,
            onclick: (e) => {
              e.preventDefault();
              // Below the sticky header, however high it wraps.
              const header = document.querySelector("header");
              const offset = getComputedStyle(header).position === "sticky" ? header.offsetHeight + 8 : 8;
              window.scrollTo({ top: window.scrollY + h.getBoundingClientRect().top - offset });
              // Tab continues in the section.
              h.tabIndex = -1;
              h.focus({ preventScroll: true });
            },
          },
          names[i],
        ),
      ),
    );
  };
  const observer = new MutationObserver(build);
  observer.observe(page, { childList: true, subtree: true });
  build();
}

// nodePods: the Pods on a Node, those with problems first, then by the
// memory they request: what runs there, and what takes the room.
function nodePods(pods) {
  if (!pods.length) return el("p", { class: "muted" }, "No Pods stored on this Node.");
  const healthy = podHealthy;
  const rows = pods.map((p) => ({ ...p, _problem: healthy(p) ? 0 : 1, _class: healthy(p) ? "" : "problem" }));
  return el(
    "div",
    {},
    el("h3", {}, `Pods on this Node (${pods.length})`),
    localTable(
      [
        { key: "namespace", label: "Namespace", value: (p) => p.namespace, cell: (p) => namespaceCell(p.namespace) },
        {
          key: "name",
          label: "Pod",
          value: (p) => p.name,
          cell: (p) => el("td", { class: "wrap" }, objectLink(p.uid, p.name)),
        },
        {
          key: "owner",
          label: "Workload",
          value: (p) => p.owner || "",
          cell: (p) => el("td", { class: "wrap" }, ownerLink(p.namespace, p.owner)),
        },
        {
          key: "status",
          label: "Status",
          value: (p) => p.status,
          sortValue: (p) => p._problem,
          cell: (p) => el("td", { class: "nowrap" + (p._problem ? " level-WARN" : "") }, p.status),
        },
        {
          key: "ready",
          label: "Ready",
          value: (p) => p.ready / Math.max(p.containers, 1),
          cell: (p) => el("td", {}, `${p.ready}/${p.containers}`),
        },
        { key: "restarts", label: "Restarts", value: (p) => p.restarts },
        {
          key: "cpuRequest",
          label: "CPU request",
          value: (p) => p.cpuRequest,
          cell: (p) => el("td", {}, p.cpuRequest ? cores(p.cpuRequest) : ""),
        },
        {
          key: "memoryRequest",
          label: "Memory request",
          value: (p) => p.memoryRequest,
          cell: (p) => el("td", {}, p.memoryRequest ? bytes(p.memoryRequest) : ""),
        },
      ],
      // Finished Pods take no room: after the scheduled ones.
      rows.sort((a, b) => b._problem - a._problem || b.scheduled - a.scheduled || b.memoryRequest - a.memoryRequest),
      "",
    ),
  );
}

// usedBy lists the workloads and Pods (without an owner) which reference
// the object, and how: what a change of it affects.
function usedBy(uid) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(uid)}/usedby`)
    .then((u) =>
      fill(
        box,
        u.users.length ? userTable(u.users) : el("p", { class: "muted" }, "Nothing stored references it."),
        u.more ? el("p", { class: "muted" }, "The first 200.") : null,
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// referencedBy lists what calls a Service: Ingresses, webhook
// configurations, APIServices: what breaks when it is down.
function referencedBy(uid) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(uid)}/referencedby`)
    .then((users) =>
      fill(
        box,
        users.length
          ? userTable(users)
          : el("p", { class: "muted" }, "No stored Ingress, route, webhook configuration or APIService calls it."),
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// userTable: objects which reference another, and how; missing ConfigMap
// keys marked.
function userTable(users) {
  return localTable(
    [
      { key: "kind", label: "Kind", value: (x) => x.kind, cls: "nowrap" },
      // A StorageClass is used in all namespaces.
      {
        key: "namespace",
        label: "Namespace",
        value: (x) => x.namespace || "",
        cell: (x) => namespaceCell(x.namespace),
      },
      {
        key: "name",
        label: "Name",
        value: (x) => x.name,
        cell: (x) => el("td", { class: "wrap" }, objectLink(x.uid, x.name)),
      },
      {
        key: "how",
        label: "How",
        value: (x) => [x.how.join(", "), ...(x.missing || []).map((m) => `missing ${m}`)].join("; "),
        sortValue: (x) => (x.missing ? "0" : "1") + x.how.join(", "),
        cell: (x) =>
          el(
            "td",
            { class: "msg" },
            x.how.join(", "),
            x.missing?.map((m) =>
              el(
                "div",
                {
                  class: "level-WARN",
                  title:
                    "The ConfigMap has no such key: a new or restarted container does not start (CreateContainerConfigError), the volume cannot be mounted (FailedMount).",
                },
                `missing ${m}`,
              ),
            ),
          ),
      },
    ],
    users,
    "kind",
  );
}

// workloadLine: a Deployment, StatefulSet or DaemonSet in one line, what
// is missing highlighted.
function workloadLine(w) {
  const short = w.ready < w.desired || w.available < w.desired || w.updated < w.desired;
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      { class: short ? "level-WARN" : "" },
      `${w.ready}/${w.desired} ready, ${w.updated} updated, ${w.available} available`,
      w.phase ? ` · ${w.phase}` : "",
      w.step ? ` · step ${w.step}` : "",
      w.stale ? el("span", { class: "muted" }, " (the controller has not seen the newest spec yet)") : null,
    ),
    w.problems?.map((p) => el("p", { class: "level-WARN" }, p)),
  );
}

// containerTable: the containers of a Pod like kubectl describe shows
// them first: state, restarts, the last termination, image, resources.
function containerTable(containers) {
  const res = (req, lim) => [req, lim ? `limit ${lim}` : ""].filter(Boolean).join(", ");
  return localTable(
    [
      {
        key: "name",
        label: "Container",
        value: (c) => c.name,
        cell: (c) =>
          el(
            "td",
            { class: "nowrap" },
            c.name,
            c.type !== "container" ? el("span", { class: "muted" }, ` ${c.type}`) : "",
          ),
      },
      {
        key: "state",
        label: "State",
        value: (c) => c.state,
        cell: (c) =>
          el(
            "td",
            {
              class: c.state.includes("OOMKilled") ? "level-CRIT" : c.problem ? "level-WARN" : "",
            },
            c.state,
            c.since
              ? el(
                  "div",
                  { class: "muted", title: c.since },
                  `${c.state === "running" ? "started " : ""}${ago(c.since)}`,
                )
              : null,
          ),
      },
      { key: "ready", label: "Ready", value: (c) => (c.ready ? "yes" : "no") },
      { key: "restarts", label: "Restarts", value: (c) => c.restarts },
      {
        key: "last",
        label: "Last termination",
        value: (c) => c.lastAt || "",
        cell: (c) =>
          el(
            "td",
            {
              class: c.last?.startsWith("OOMKilled") ? "level-CRIT" : "",
              "data-csv": c.last ? `${c.last} ${c.lastAt}` : "",
            },
            c.last || "",
            c.lastAt ? el("div", { class: "muted", title: c.lastAt }, ago(c.lastAt)) : null,
          ),
      },
      { key: "image", label: "Image", value: (c) => c.image, cls: "wrap" },
      { key: "cpu", label: "CPU", value: (c) => res(c.cpuRequest, c.cpuLimit) },
      { key: "memory", label: "Memory", value: (c) => res(c.memoryRequest, c.memoryLimit) },
    ],
    containers,
    "",
  );
}

// conditionPolarity: the status a condition type has when all is well;
// types not listed are shown without judgement.
const conditionPolarity = {
  Ready: "True",
  Available: "True",
  Progressing: "True",
  Initialized: "True",
  ContainersReady: "True",
  PodScheduled: "True",
  PodReadyToStartContainers: "True",
  MemoryPressure: "False",
  DiskPressure: "False",
  PIDPressure: "False",
  NetworkUnavailable: "False",
  ReplicaFailure: "False",
  Failed: "False",
};

// conditionsNow: the conditions an object has now, those which are not
// as they should be first.
function conditionsNow(conditions) {
  // A finished Pod is not Ready on purpose.
  const bad = (c) =>
    conditionPolarity[c.type] !== undefined && c.status !== conditionPolarity[c.type] && c.reason !== "PodCompleted";
  const rows = conditions.map((c) => ({ ...c, _bad: bad(c) ? 1 : 0, _class: bad(c) ? "problem" : "" }));
  rows.sort((a, b) => b._bad - a._bad || a.type.localeCompare(b.type));
  return localTable(
    [
      { key: "type", label: "Condition", value: (c) => c.type, cls: "nowrap" },
      {
        key: "status",
        label: "Status",
        value: (c) => c.status,
        cell: (c) => el("td", { class: c._bad ? "level-WARN" : "" }, c.status),
      },
      { key: "reason", label: "Reason", value: (c) => c.reason || "", cls: "nowrap" },
      { key: "message", label: "Message", value: (c) => c.message || "", cls: "msg" },
      {
        key: "since",
        label: "Since",
        value: (c) => c.lastTransitionTime || "",
        cell: (c) => timeCell(c.lastTransitionTime),
      },
    ],
    rows,
    "",
  );
}

// autoscalerLine: a HorizontalPodAutoscaler in one line: replicas now and
// wanted within min and max (marked at max: more load gets no more Pods),
// each metric now against its target, a link to what it scales.
function autoscalerLine(a, namespace) {
  const [kind, name] = a.target.split("/");
  const res = workloadResource[kind];
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      { class: a.atMax ? "level-WARN" : "" },
      `${a.current} replicas, wants ${a.desired} (min ${a.min}, max ${a.max})`,
      a.atMax ? " · at max" : "",
      " · scales ",
      res
        ? el(
            "a",
            { href: hashFor("objects", [], new URLSearchParams({ resource: res, namespace, q: name })) },
            a.target,
          )
        : a.target,
    ),
    a.metrics?.length ? el("p", { class: "muted" }, a.metrics.join(" · ")) : null,
  );
}

// jobLine: a Job (running, succeeded, failed of completions, done) or a
// CronJob (schedule, suspended, last run and last success) in one line.
function jobLine(j) {
  if (j.schedule) {
    // The last run started after the last success and none runs now: it
    // failed (or was never created). Without lastSuccessfulTime (older
    // clusters) nothing is judged.
    const failing =
      j.active === 0 && j.lastSchedule && j.lastSuccessful && Date.parse(j.lastSchedule) > Date.parse(j.lastSuccessful);
    return el(
      "div",
      { class: "workload-line" },
      el(
        "p",
        {},
        `schedule ${j.schedule}`,
        j.suspended ? el("span", { class: "level-WARN" }, " · suspended") : "",
        ` · ${j.active} running`,
        " · last started ",
        j.lastSchedule ? el("span", { title: j.lastSchedule }, ago(j.lastSchedule)) : "never",
        " · last succeeded ",
        j.lastSuccessful
          ? el("span", { title: j.lastSuccessful, class: failing ? "level-WARN" : "" }, ago(j.lastSuccessful))
          : el("span", { class: "muted" }, "not known"),
      ),
    );
  }
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      { class: j.done?.startsWith("Failed") ? "level-WARN" : "" },
      `${j.active} running, ${j.succeeded} succeeded`,
      j.completions ? ` of ${j.completions}` : "",
      `, ${j.failed} failed`,
      j.done ? ` · ${j.done}` : "",
      j.suspended ? el("span", { class: "level-WARN" }, " · suspended") : "",
    ),
  );
}

// ingressTable: the rules of an Ingress, each host and path with the
// Service (linked) and port it sends to; a missing Service or port marked.
function ingressTable(rules) {
  return localTable(
    [
      { key: "host", label: "Host", value: (r) => r.host, cls: "nowrap" },
      { key: "path", label: "Path", value: (r) => r.path, cls: "wrap" },
      {
        key: "service",
        label: "Backend",
        value: (r) => r.service || r.resource || "",
        cell: (r) =>
          el(
            "td",
            { class: "nowrap" },
            r.resource || (r.serviceUid ? objectLink(r.serviceUid, r.service) : r.service || ""),
            r.port ? `:${r.port}` : "",
          ),
      },
      {
        key: "problem",
        label: "Problem",
        value: (r) => r.problem || "",
        cell: (r) => el("td", { class: r.problem ? "level-WARN" : "" }, r.problem || ""),
      },
    ],
    rules,
    "",
  );
}

// servicePortTable: each port of a Service and the container ports it
// reaches in the Pods it selects; a named targetPort no Pod has is marked
// (connection refused).
function servicePortTable(svc) {
  return localTable(
    [
      {
        key: "port",
        label: "Port",
        value: (p) => p.port,
        cell: (p) =>
          el(
            "td",
            { class: "nowrap" },
            `${p.port}/${p.protocol}`,
            p.name ? el("span", { class: "muted" }, ` ${p.name}`) : "",
          ),
      },
      { key: "targetPort", label: "Target port", value: (p) => p.targetPort },
      {
        key: "lands",
        label: "In the Pods",
        value: (p) => (p.lands || []).join("; "),
        cell: (p) =>
          el(
            "td",
            { class: p.missing ? "level-WARN" : "" },
            p.missing
              ? `no Pod has a port named ${p.targetPort}`
              : svc.pods
                ? (p.lands || []).map((l) => el("div", {}, l))
                : el("span", { class: "muted" }, "no Pod selected"),
          ),
      },
    ],
    svc.ports,
    "",
  );
}

// volumeLine: a PVC (phase, bound PV linked, class, modes, requested and
// actual size) or a PV (phase, its claim linked, reclaim policy) in one
// line; not Bound marked.
function volumeLine(v, resource) {
  const pvc = resource === "persistentvolumeclaims";
  const other = v.other ? (v.otherUid ? objectLink(v.otherUid, v.other) : v.other) : null;
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      {},
      // Pending (WaitForFirstConsumer) and Available are normal.
      el(
        "span",
        {
          class: v.phase === "Lost" ? "level-CRIT" : v.phase === "Released" || v.phase === "Failed" ? "level-WARN" : "",
        },
        v.phase || "no phase",
      ),
      other ? [pvc ? " to PV " : " by claim ", other] : pvc ? " · no PV yet" : "",
      v.staleClaim ? el("span", { class: "muted" }, " (a PVC of that name was created anew)") : "",
      v.storageClass ? ` · class ${v.storageClass}` : v.noClass ? " · no class" : pvc ? " · default class" : "",
      v.accessModes?.length ? ` · ${v.accessModes.join(", ")}` : "",
      v.requested ? ` · requested ${v.requested}` : "",
      v.capacity ? ` · ${pvc ? "has" : "capacity"} ${v.capacity}` : "",
      v.resizing ? el("span", { class: "muted" }, " (resizing)") : "",
      v.reclaimPolicy ? ` · reclaim ${v.reclaimPolicy}` : "",
    ),
  );
}

// podLine: a Pod in one line like kubectl get pod -o wide: phase (with the
// reason of an evicted or failed one), Node (linked), IP, QoS, priority,
// started.
function podLine(p) {
  const bad = p.phase === "Failed" || p.phase === "Unknown";
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      {},
      el("span", { class: bad ? "level-WARN" : "" }, p.phase || "no phase", p.reason ? ` (${p.reason})` : ""),
      p.terminating
        ? el("span", { class: "level-WARN", title: p.terminating }, ` · terminating since ${ago(p.terminating)}`)
        : "",
      p.node ? [" on ", p.nodeUid ? objectLink(p.nodeUid, p.node) : p.node] : " · not scheduled",
      p.ip ? ` · IP ${p.ip}` : "",
      p.qosClass ? ` · QoS ${p.qosClass}` : "",
      p.priority ? ` · priority ${p.priority}` : "",
      p.started ? [" · started ", el("span", { title: p.started }, ago(p.started))] : "",
    ),
    p.message ? el("p", { class: bad ? "level-WARN" : "muted" }, p.message) : null,
  );
}

// serviceLine: a Service in one line: type, cluster IP, external
// addresses; a LoadBalancer still without an address marked.
function serviceLine(s) {
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      {},
      s.type,
      s.clusterIP === "None" ? " · headless" : s.clusterIP ? ` · cluster IP ${s.clusterIP}` : "",
      s.external?.length ? ` · ${s.type === "ExternalName" ? "name" : "external"} ${s.external.join(", ")}` : "",
      s.pending ? el("span", { class: "level-WARN" }, " · no load balancer address yet") : "",
      s.sessionAffinity ? ` · session affinity ${s.sessionAffinity}` : "",
    ),
  );
}

// budgetLine: a PodDisruptionBudget in one line: healthy of expected,
// how many may go; none allowed marked (evictions of healthy Pods are
// refused, a node drain waits). Not marked while the controller has not
// seen the newest spec: the numbers are of the old one.
function budgetLine(b) {
  const blocked = !b.stale && b.disruptionsAllowed === 0 && b.expected > 0;
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      {},
      el(
        "span",
        { class: !b.stale && b.currentHealthy < b.desiredHealthy ? "level-WARN" : "" },
        `${b.currentHealthy} of ${b.expected} Pods healthy (${b.desiredHealthy} needed)`,
      ),
      " · ",
      el(
        "span",
        blocked ? { class: "level-WARN", title: "Evictions of healthy Pods are refused: a node drain waits." } : {},
        `${b.disruptionsAllowed} disruption${b.disruptionsAllowed === 1 ? "" : "s"} allowed`,
      ),
      b.minAvailable ? ` · min available ${b.minAvailable}` : "",
      b.maxUnavailable ? ` · max unavailable ${b.maxUnavailable}` : "",
      b.unhealthyPodEvictionPolicy ? ` · unhealthy Pods: ${b.unhealthyPodEvictionPolicy}` : "",
      b.stale ? el("span", { class: "muted" }, " (the controller has not seen the newest spec yet)") : null,
    ),
    b.problem ? el("p", { class: "level-WARN" }, b.problem) : null,
  );
}

// roleCell: the role of a binding, linked; one konmon stores the kind of
// but not this one marked (the binding grants nothing).
function roleCell(r) {
  const text = `${r.kind}/${r.name}`;
  return r.missing
    ? el("span", { class: "level-WARN", title: "Not stored: the binding grants nothing." }, text, " (missing)")
    : objectLink(r.uid, text);
}

// bindingSummary: a RoleBinding or ClusterRoleBinding: its role and the
// subjects it grants it to (ServiceAccounts linked).
function bindingSummary(b, namespace) {
  return [
    el(
      "div",
      { class: "workload-line" },
      el(
        "p",
        {},
        "Grants ",
        roleCell(b.role),
        namespace
          ? ` in the namespace ${namespace}${b.role.kind === "ClusterRole" ? " (a ClusterRole bound by a RoleBinding applies only there)" : ""}`
          : " in all namespaces",
      ),
    ),
    el("h2", {}, `Subjects (${b.subjects.length})`),
    b.subjects.length
      ? localTable(
          [
            { key: "kind", label: "Kind", value: (x) => x.kind, cls: "nowrap" },
            {
              key: "namespace",
              label: "Namespace",
              value: (x) => x.namespace || "",
              cell: (x) => namespaceCell(x.namespace),
            },
            {
              key: "name",
              label: "Name",
              value: (x) => x.name,
              cell: (x) => el("td", { class: "wrap" }, objectLink(x.uid, x.name)),
            },
          ],
          b.subjects,
          "kind",
        )
      : el("p", { class: "muted" }, "None: it grants nothing."),
  ];
}

// grants lists the RoleBindings and ClusterRoleBindings which grant a
// role to a ServiceAccount: directly, or through a group it is in.
function grants(uid) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(uid)}/bindings`)
    .then((g) =>
      fill(
        box,
        g.length
          ? localTable(
              [
                {
                  key: "binding",
                  label: "Binding",
                  value: (x) => `${x.binding.kind}/${x.binding.name}`,
                  cell: (x) =>
                    el("td", { class: "wrap" }, objectLink(x.binding.uid, `${x.binding.kind}/${x.binding.name}`)),
                },
                {
                  key: "scope",
                  label: "Where",
                  value: (x) => x.binding.namespace || "",
                  cell: (x) =>
                    x.binding.namespace ? namespaceCell(x.binding.namespace) : el("td", {}, "all namespaces"),
                },
                {
                  key: "role",
                  label: "Role",
                  value: (x) => `${x.role.kind}/${x.role.name}`,
                  cell: (x) => el("td", { class: "wrap" }, roleCell(x.role)),
                },
                { key: "via", label: "Names it as", value: (x) => x.via, cls: "msg" },
              ],
              g,
              "",
            )
          : el("p", { class: "muted" }, "No stored binding grants it a role."),
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// subjectList: the subjects of a binding in one cell, ServiceAccounts
// linked.
function subjectList(subjects) {
  return subjects.flatMap((x, i) => [
    i ? ", " : "",
    x.kind === "ServiceAccount"
      ? ["ServiceAccount ", objectLink(x.uid, `${x.namespace}/${x.name}`)]
      : `${x.kind} ${x.namespace ? `${x.namespace}/` : ""}${x.name}`,
  ]);
}

// boundBy lists the bindings which grant a Role or ClusterRole, with
// their subjects: who can do what it allows; for a ClusterRole also those
// it is aggregated into.
function boundBy(uid) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(uid)}/boundby`)
    .then((b) =>
      fill(
        box,
        b.aggregatedInto.length
          ? el(
              "p",
              {},
              "Aggregated into ",
              b.aggregatedInto.flatMap((r, i) => [i ? ", " : "", objectLink(r.uid, `${r.kind}/${r.name}`)]),
              el("span", { class: "muted" }, ": who is bound to them has its rules too."),
            )
          : null,
        b.bindings.length
          ? localTable(
              [
                {
                  key: "binding",
                  label: "Binding",
                  value: (x) => `${x.binding.kind}/${x.binding.name}`,
                  cell: (x) =>
                    el("td", { class: "wrap" }, objectLink(x.binding.uid, `${x.binding.kind}/${x.binding.name}`)),
                },
                {
                  key: "scope",
                  label: "Where",
                  value: (x) => x.binding.namespace || "",
                  cell: (x) =>
                    x.binding.namespace ? namespaceCell(x.binding.namespace) : el("td", {}, "all namespaces"),
                },
                {
                  key: "subjects",
                  label: "Subjects",
                  value: (x) =>
                    x.subjects.map((s) => `${s.kind} ${s.namespace ? `${s.namespace}/` : ""}${s.name}`).join(", "),
                  cell: (x) => el("td", { class: "msg" }, x.subjects.length ? subjectList(x.subjects) : "none"),
                },
              ],
              b.bindings,
              "scope",
            )
          : el("p", { class: "muted" }, `No stored binding grants it${b.aggregatedInto.length ? " directly" : ""}.`),
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// crdSummary: a CustomResourceDefinition: what it defines, how many of
// its objects konmon stores, its versions; stored versions other than the
// storage version marked (objects in them must be migrated before the
// version can be removed).
function crdSummary(c) {
  const objects = (deleted) =>
    hashFor(
      "objects",
      [],
      new URLSearchParams(deleted ? { resource: c.resource, deleted: "1" } : { resource: c.resource }),
    );
  return [
    el(
      "div",
      { class: "workload-line" },
      el(
        "p",
        {},
        `Defines ${c.kind} (${c.resource}), ${c.scope === "Cluster" ? "cluster-scoped" : "namespaced"} · `,
        c.objects
          ? el("a", { href: objects(false) }, `${c.objects} object${c.objects === 1 ? "" : "s"} stored`)
          : [
              el(
                "span",
                { class: "muted" },
                "none stored (there are none, the type is excluded, konmon may not read it, or it does not watch it yet) · ",
              ),
              el("a", { href: objects(true) }, "deleted ones"),
            ],
        c.scope === "Cluster" ? null : el("span", { class: "muted" }, " (in the namespaces konmon looks into)"),
      ),
      c.migrate?.length
        ? el(
            "p",
            { class: c.notServed?.length ? "level-WARN" : "" },
            `Objects may still be stored as ${c.migrate.join(", ")}${c.notServed?.length ? ` (no longer served: ${c.notServed.join(", ")})` : ""}: before a version can be removed, rewrite every object (storage migration) and remove it from status.storedVersions.`,
          )
        : null,
    ),
    el("h2", {}, `Versions (${c.versions.length})`),
    localTable(
      [
        { key: "name", label: "Version", value: (v) => v.name, cls: "nowrap" },
        { key: "served", label: "Served", value: (v) => (v.served ? "yes" : "no") },
        { key: "storage", label: "Storage", value: (v) => (v.storage ? "yes" : "") },
        {
          key: "stored",
          label: "In storedVersions",
          value: (v) => (c.storedVersions.includes(v.name) ? "yes" : ""),
        },
        {
          key: "deprecated",
          label: "Deprecated",
          value: (v) => (v.deprecated ? v.warning || "yes" : ""),
          cls: "msg",
        },
      ],
      c.versions,
      "",
    ),
  ];
}

// quotaSummary: a ResourceQuota: its scopes, each resource used against
// hard.
function quotaSummary(q) {
  return [
    q.scopes?.length ? el("p", {}, `Counts only: ${q.scopes.join(", ")}.`) : null,
    q.pending ? el("p", { class: "muted" }, "The quota controller has not computed the usage yet.") : null,
    el("h2", {}, `Used (${q.items.length})`),
    quotaTable(q),
  ];
}

// limitTable: the limits of a LimitRange: per type and resource min, max
// and the max limit/request ratio; for containers the defaults one
// without requests or limits gets.
function limitTable(limits) {
  const col = (key, label) => ({ key, label, value: (l) => l[key] || "", cls: "nowrap" });
  return limits.length
    ? localTable(
        [
          col("type", "Type"),
          col("resource", "Resource"),
          col("defaultRequest", "Default request"),
          col("default", "Default limit"),
          col("min", "Min"),
          col("max", "Max"),
          col("maxRatio", "Max limit/request"),
        ],
        limits,
        "type",
      )
    : el("p", { class: "muted" }, "No limits.");
}

// webhookTable: the webhooks of a webhook configuration: the Service
// called (linked), what it intercepts, and what a failure does
// (FailurePolicy Fail: requests are refused while it is down).
function webhookTable(hooks) {
  return hooks.length
    ? localTable(
        [
          { key: "name", label: "Webhook", value: (h) => h.name, cls: "wrap" },
          {
            key: "service",
            label: "Calls",
            value: (h) => h.service || h.url || "",
            cell: (h) =>
              el(
                "td",
                { class: "wrap", "data-csv": h.service || h.url || "" },
                h.service ? objectLink(h.serviceUid, h.service) : h.url || "",
                h.service && !h.serviceUid ? el("span", { class: "muted" }, " (not stored)") : null,
              ),
          },
          {
            key: "rules",
            label: "Intercepts",
            value: (h) => h.rules.join("; "),
            cell: (h) =>
              el(
                "td",
                { class: "msg", "data-csv": h.rules.join("; ") },
                h.rules.length ? h.rules.map((r) => el("div", {}, r)) : el("span", { class: "muted" }, "nothing"),
                h.namespaceSelector ? el("div", { class: "muted" }, `namespaces: ${h.namespaceSelector}`) : null,
                h.objectSelector ? el("div", { class: "muted" }, `objects: ${h.objectSelector}`) : null,
                h.matchConditions
                  ? el(
                      "div",
                      { class: "muted" },
                      `${h.matchConditions} match condition${h.matchConditions === 1 ? "" : "s"}`,
                    )
                  : null,
              ),
          },
          {
            key: "failurePolicy",
            label: "On failure",
            value: (h) => h.failurePolicy,
            cell: (h) =>
              el(
                "td",
                {
                  class: "nowrap",
                  "data-csv": h.failurePolicy,
                  title:
                    h.failurePolicy === "Fail"
                      ? "Requests it intercepts are refused while it cannot be reached."
                      : "Requests pass while it cannot be reached.",
                },
                h.failurePolicy === "Fail" ? "refuse" : "ignore",
                ` (${h.failurePolicy})`,
              ),
          },
          {
            key: "timeout",
            label: "Timeout",
            value: (h) => h.timeout,
            cell: (h) => el("td", { "data-csv": String(h.timeout) }, `${h.timeout}s`),
          },
          {
            key: "other",
            label: "Other",
            value: (h) =>
              [
                h.sideEffects ? `side effects ${h.sideEffects}` : "",
                h.reinvocation ? `reinvocation ${h.reinvocation}` : "",
              ]
                .filter(Boolean)
                .join(", "),
            cls: "msg",
          },
        ],
        hooks,
        "",
      )
    : el("p", { class: "muted" }, "No webhooks.");
}

// apiServiceLine: an APIService in one line: the group/version it serves,
// locally or by a Service (linked). Available is in "Conditions now".
function apiServiceLine(a) {
  return el(
    "div",
    { class: "workload-line" },
    el(
      "p",
      {},
      `Serves ${a.groupVersion} `,
      a.service
        ? [
            "by the Service ",
            objectLink(a.serviceUid, a.service),
            a.serviceUid ? "" : el("span", { class: "muted" }, " (not stored)"),
          ]
        : "locally (the API server itself)",
    ),
  );
}

// statefulVolumes: the PVCs of a StatefulSet, <template>-<name>-<ordinal>,
// with the usage of their volumes; those whose Pod is not stored (left
// after a scale-down) marked: they still cost storage.
function statefulVolumes(o) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(o.uid)}/volumes`)
    .then((data) =>
      fill(
        box,
        data.note ? el("p", { class: "muted" }, data.note) : null,
        data.volumes.length
          ? localTable(
              [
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
                                "A directory on the node's filesystem (local-path): the numbers are the node's disk",
                            },
                            "node filesystem",
                          )
                        : null,
                    ),
                },
                { key: "template", label: "Template", value: (v) => v.template, cls: "nowrap" },
                {
                  key: "ordinal",
                  label: "Ordinal",
                  value: (v) => v.ordinal,
                  cell: (v) =>
                    el(
                      "td",
                      v.noPod
                        ? {
                            class: "nowrap level-WARN",
                            title: "Its Pod is not stored: left after a scale-down, or not created yet.",
                          }
                        : { class: "nowrap" },
                      String(v.ordinal),
                      v.noPod ? " (no Pod)" : "",
                    ),
                },
                {
                  key: "capacity",
                  label: "Size",
                  value: (v) => v.capacityBytes ?? -1,
                  cell: (v) =>
                    el(
                      "td",
                      { class: "nowrap" },
                      v.capacityBytes ? bytes(v.capacityBytes) : v.requested ? `${v.requested} requested` : "",
                    ),
                },
                {
                  key: "used",
                  label: "Used",
                  value: (v) => v.usedBytes ?? -1,
                  cell: (v) => el("td", { class: "nowrap" }, v.usedBytes !== undefined ? bytes(v.usedBytes) : ""),
                },
                {
                  key: "free",
                  label: "Free",
                  value: (v) => v.freePercent ?? 101,
                  cell: (v) => percentCell(v.freePercent),
                },
              ],
              data.volumes.sort((a, b) => a.ordinal - b.ordinal || a.template.localeCompare(b.template)),
              "",
            )
          : el("p", { class: "muted" }, "No PVC of its templates stored."),
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// selectedBy lists the Services, PodDisruptionBudgets and NetworkPolicies
// whose selector matches the Pods of a workload (its pod template) or a
// Pod, and the HorizontalPodAutoscalers which scale it.
function selectedBy(o) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  api(`/api/objects/${encodeURIComponent(o.uid)}/selectedby`)
    .then((r) =>
      fill(
        box,
        r.done
          ? el("p", { class: "muted" }, "Finished or terminating: Services and budgets no longer act on it.")
          : null,
        r.users.length
          ? userTable(r.users)
          : el(
              "p",
              { class: "muted" },
              "No stored Service, PodDisruptionBudget, NetworkPolicy or autoscaler selects it.",
            ),
        r.noPdb
          ? el(
              "p",
              { class: "muted" },
              `${r.noPdb} replicas, but no PodDisruptionBudget covers them: a node drain may evict them all at once.`,
            )
          : null,
        r.pdbs > 1
          ? el(
              "p",
              { class: "level-WARN" },
              "Several PodDisruptionBudgets select its Pods: evictions of them fail (a node drain waits).",
            )
          : null,
        r.templateLabels
          ? el(
              "p",
              { class: "small muted" },
              "Matched against the labels of its pod template; labels the controller adds to the Pods (like pod-template-hash) are not.",
            )
          : null,
      ),
    )
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// drainCheck: what `kubectl drain` would do on a Node: the budgets which
// make it hang and the Pods which fit nowhere else (the open findings of
// pdb-blocks-drain and node-loss-capacity), the flags it needs, the Pods
// it loses (no controller) and the emptyDir data deleted.
function drainCheck(node) {
  const box = el("div", {}, el("p", { class: "muted" }, "Loading…"));
  Promise.all([api(`/api/nodes/${encodeURIComponent(node)}/drain`), api("/api/findings")])
    .then(([pods, f]) => {
      const blockers = (f.findings || []).filter(
        (x) =>
          !x.resolved &&
          !x.ignored &&
          ((x.check === "pdb-blocks-drain" && (x.details?.nodes || "").split(",").includes(node)) ||
            (x.check === "node-loss-capacity" && x.kind === "Node" && x.name === node)),
      );
      const flags = ["--ignore-daemonsets", "--delete-emptydir-data", "--force"].filter((fl) =>
        pods.some((p) => p.flags?.includes(fl)),
      );
      const cmd = ["kubectl drain", node, ...flags].join(" ");
      const count = (a) => pods.filter((p) => p.action === a).length;
      const notable = pods.filter((p) => p.action === "unmanaged" || p.emptyDir?.length);
      fill(
        box,
        el(
          "p",
          {},
          `${count("evict") + count("unmanaged")} Pods evicted`,
          count("skip") ? `, ${count("skip")} skipped (DaemonSet, static)` : "",
          count("delete") ? `, ${count("delete")} finished ones deleted` : "",
          ".",
        ),
        el("p", {}, el("code", {}, cmd), " ", copyButton(cmd, "copy")),
        blockers.length
          ? [
              el("h3", {}, `What makes it hang or leaves Pods without a Node (${blockers.length})`),
              el(
                "ul",
                {},
                blockers.map((x) =>
                  el("li", {}, levelSpan(x.level), " ", objectLink(x.uid, `${x.kind}/${x.name}`), `: ${x.message}`),
                ),
              ),
            ]
          : el(
              "p",
              { class: "muted" },
              "No open finding of pdb-blocks-drain or node-loss-capacity names this Node. They are as of the last check run (node-loss-capacity every 10 minutes, not for a Node which is not ready or the only one); konmon drain-check NODE checks now.",
            ),
        notable.length
          ? [
              el("h3", {}, `Pods which lose something (${notable.length})`),
              localTable(
                [
                  {
                    key: "name",
                    label: "Pod",
                    value: (p) => `${p.namespace}/${p.name}`,
                    cell: (p) => el("td", { class: "wrap" }, objectLink(p.uid, `${p.namespace}/${p.name}`)),
                  },
                  {
                    key: "what",
                    label: "Lost",
                    value: (p) =>
                      [
                        p.action === "unmanaged"
                          ? "the Pod: no controller recreates it (evicted only with --force)"
                          : "",
                        p.emptyDir?.length ? `emptyDir data: ${p.emptyDir.join(", ")}` : "",
                      ]
                        .filter(Boolean)
                        .join("; "),
                    cls: "msg",
                  },
                ],
                notable,
                "name",
              ),
            ]
          : null,
      );
    })
    .catch((err) => fill(box, el("p", { class: "error" }, err.message)));
  return box;
}

// routeSummary: an HTTPRoute or GRPCRoute: the Gateways it attaches to
// with what their controller says (not accepted, refs not resolved
// marked), its backends per rule (Services linked).
function routeSummary(r) {
  return [
    r.hostnames?.length ? el("p", {}, `Hostnames: ${r.hostnames.join(", ")}`) : null,
    el("h2", {}, `Parents (${r.parents.length})`),
    r.parents.length
      ? localTable(
          [
            {
              key: "ref",
              label: "Parent",
              value: (p) => p.ref,
              cell: (p) =>
                el(
                  "td",
                  { class: "wrap" },
                  objectLink(p.uid, p.ref),
                  p.linkable && !p.uid ? el("span", { class: "muted" }, " (not stored)") : null,
                ),
            },
            {
              key: "status",
              label: "Status",
              value: (p) => (p.conditions || []).join("; "),
              sortValue: (p) => (p.problem ? 0 : 1),
              cell: (p) =>
                el(
                  "td",
                  { class: "msg" + (p.problem ? " level-WARN" : "") },
                  p.conditions?.length ? p.conditions.join("; ") : el("span", { class: "muted" }, "no status yet"),
                ),
            },
          ],
          r.parents,
          "status",
        )
      : el("p", { class: "muted" }, "No parents: it attaches to no Gateway."),
    el("h2", {}, `Backends (${r.backends.length})`),
    r.backends.length
      ? localTable(
          [
            { key: "rule", label: "Rule", value: (b) => b.rule, cls: "msg" },
            {
              key: "backend",
              label: "Backend",
              value: (b) => b.backend,
              cell: (b) =>
                el(
                  "td",
                  { class: "wrap" },
                  b.backend
                    ? objectLink(b.uid, b.backend)
                    : el("span", { class: "muted" }, "none (a redirect or filters only)"),
                  b.linkable && !b.uid ? el("span", { class: "muted" }, " (not stored)") : null,
                  b.noPort ? el("span", { class: "level-WARN" }, " (no port: a Service backend needs one)") : null,
                ),
            },
            { key: "weight", label: "Weight", value: (b) => (b.backend ? b.weight : "") },
          ],
          r.backends,
          "",
        )
      : el("p", { class: "muted" }, "No backends."),
  ];
}

// gatewaySummary: a Gateway: its class (linked), addresses, listeners
// with TLS certificates (Secrets linked), attached routes and conditions
// not as they should be.
function gatewaySummary(g) {
  return [
    el(
      "div",
      { class: "workload-line" },
      el(
        "p",
        {},
        "Class ",
        objectLink(g.classUid, g.class),
        g.addresses?.length
          ? ` · addresses ${g.addresses.join(", ")}`
          : el("span", { class: "muted" }, " · no address yet"),
      ),
      g.problems?.map((p) => el("p", { class: "level-WARN" }, p)),
    ),
    el("h2", {}, `Listeners (${g.listeners.length})`),
    localTable(
      [
        { key: "name", label: "Listener", value: (l) => l.name, cls: "nowrap" },
        { key: "port", label: "Port", value: (l) => l.port, cell: (l) => el("td", {}, `${l.port} ${l.protocol}`) },
        { key: "hostname", label: "Hostname", value: (l) => l.hostname || "*", cls: "wrap" },
        {
          key: "tls",
          label: "Certificates",
          value: (l) => (l.certificates || []).map((c) => c.name).join(", "),
          cell: (l) =>
            el(
              "td",
              { class: "wrap" },
              (l.certificates || []).flatMap((c, i) => [
                i ? ", " : "",
                objectLink(c.uid, c.kind === "Secret" ? c.name : `${c.kind} ${c.name}`),
              ]),
            ),
        },
        {
          key: "routes",
          label: "Routes",
          value: (l) => l.attachedRoutes ?? -1,
          cell: (l) => el("td", {}, l.attachedRoutes === undefined ? "" : String(l.attachedRoutes)),
        },
        {
          key: "problems",
          label: "Problems",
          value: (l) => (l.problems || []).join("; "),
          cell: (l) =>
            el("td", { class: l.problems?.length ? "msg level-WARN" : "msg" }, (l.problems || []).join("; ")),
        },
      ],
      g.listeners,
      "",
    ),
  ];
}

// logBox: the last lines of the logs of a container of a live Pod, read
// from the cluster when opened (konmon does not store logs).
function logBox(o, open) {
  if (o.deletedAt) return el("p", { class: "muted" }, "The Pod is gone; konmon does not store logs.");
  if (!o.logs)
    return el(
      "p",
      { class: "muted" },
      "Logs are read from the cluster only with konmon web --logs (konmon run --web-logs). ",
      "Or see the kubectl logs commands below.",
    );
  const state = {
    container: open?.get("logs") || "",
    previous: open?.get("previous") === "1",
    timestamps: false,
    lines: 200,
    text: "",
    filter: "",
    note: "",
    name: "",
  };
  const containerSel = el("select", {
    "aria-label": "container",
    onchange: (e) => load({ container: e.target.value }),
  });
  const instanceSel = el(
    "select",
    { "aria-label": "instance", onchange: (e) => load({ previous: e.target.value === "previous" }) },
    el("option", { value: "current" }, "current instance"),
    el("option", { value: "previous" }, "previous instance"),
  );
  const linesSel = el(
    "select",
    { "aria-label": "lines", onchange: (e) => load({ lines: Number(e.target.value) }) },
    [200, 1000, 5000].map((n) => el("option", { value: n }, `last ${n} lines`)),
  );
  const timestamps = el(
    "label",
    { title: "The time the container runtime received each line (UTC)" },
    el("input", { type: "checkbox", onchange: (e) => load({ timestamps: e.target.checked }) }),
    " timestamps",
  );
  const filter = el("input", {
    type: "search",
    placeholder: "filter lines",
    "aria-label": "filter lines",
    oninput: (e) => {
      state.filter = e.target.value;
      show();
    },
  });
  const note = el("p", { class: "muted" });
  const pre = el("pre", { class: "logs" });
  const download = el(
    "button",
    {
      onclick: () => saveFile(state.text, state.name, "text/plain"),
    },
    "download",
  );
  const reload = el("button", { onclick: () => load({}) }, "reload");
  let controller = null;
  function show() {
    const all = state.text ? state.text.replace(/\n$/, "").split("\n") : [];
    const needle = state.filter.toLowerCase();
    const lines = needle ? all.filter((l) => l.toLowerCase().includes(needle)) : all;
    pre.textContent = lines.join("\n");
    pre.hidden = !lines.length;
    download.disabled = !state.text;
    fill(note, needle ? `${lines.length} of ${all.length} lines match. ` : "", state.note);
  }
  async function load(change) {
    Object.assign(state, change);
    controller?.abort();
    controller = new AbortController();
    const q = new URLSearchParams({ lines: state.lines });
    if (state.container) q.set("container", state.container);
    if (state.previous) q.set("previous", "1");
    if (state.timestamps) q.set("timestamps", "1");
    fill(note, "Loading…");
    try {
      const r = await api(`/api/objects/${encodeURIComponent(o.uid)}/logs?${q}`, controller.signal);
      state.container = r.container;
      state.text = r.logs;
      // Of the logs shown: the choice may change while they load.
      state.name = `${o.name}_${r.container}${r.previous ? "_previous" : ""}${r.timestamps ? "_timestamps" : ""}.log`;
      fill(
        containerSel,
        r.containers.map((c) =>
          el(
            "option",
            { value: c.name },
            c.name,
            c.type !== "container" ? ` (${c.type})` : "",
            c.restarts ? `, ${c.restarts} restart${c.restarts === 1 ? "" : "s"}` : "",
          ),
        ),
      );
      containerSel.value = r.container;
      const cur = r.containers.find((c) => c.name === r.container);
      instanceSel.value = state.previous ? "previous" : "current";
      instanceSel.options[1].disabled = !cur?.previous && !state.previous;
      state.note =
        r.message ||
        [
          r.logs ? `Read ${new Date().toLocaleTimeString()}.` : "No log lines.",
          r.truncated ? " Cut to the last 1 MiB." : "",
        ].join("");
      show();
    } catch (e) {
      if (e.name === "AbortError") return;
      state.text = "";
      state.note = el("span", { class: "level-WARN" }, String(e.message || e));
      show();
    }
  }
  const box = el(
    "details",
    {
      open: !!open,
      ontoggle: (e) => {
        if (e.target.open && !controller) load({});
      },
    },
    el("summary", {}, "Last lines of the logs, read from the cluster"),
    el("div", { class: "logbar" }, containerSel, instanceSel, linesSel, timestamps, filter, reload, download),
    note,
    pre,
  );
  // Opened by a link (logs=): load at once and show it.
  if (open) {
    load({});
    // A reload or Back does not read them again.
    const p = new URLSearchParams(location.hash.split("?")[1] || "");
    p.delete("logs");
    p.delete("previous");
    history.replaceState(null, "", location.hash.split("?")[0] + (p.size ? "?" + p : ""));
    requestAnimationFrame(() => {
      // Below the sticky header, like the links to the sections.
      const header = document.querySelector("header");
      const offset = getComputedStyle(header).position === "sticky" ? header.offsetHeight + 8 : 8;
      window.scrollTo({ top: window.scrollY + box.getBoundingClientRect().top - offset - 40 });
    });
  }
  return box;
}

// crashLogBox: the stored logs of the container instances of a Pod which
// failed (konmon run --store-crash-logs), newest first; nothing if there
// are none or they are not shown. crash ("container:restart", from the
// Crashes page) opens that one and scrolls to it.
function crashLogBox(o, crash) {
  const token = routing;
  const box = el("div", {});
  api(`/api/objects/${encodeURIComponent(o.uid)}/crashlogs`)
    .then((logs) => {
      if (token !== routing) return;
      const wanted = crash ? logs.findIndex((c) => `${c.container}:${c.restartCount}` === crash) : -1;
      const opened = wanted >= 0 ? wanted : 0;
      // A link to one which is gone (pruned): say so, at the top.
      const missing =
        crash && wanted < 0
          ? el("p", { class: "error" }, `No stored crash log of ${crash.replace(":", " restart ")} (pruned?).`)
          : null;
      if (!logs.length) {
        if (missing) fill(box, el("h2", {}, "Crash logs"), missing);
        return;
      }
      fill(
        box,
        el("h2", {}, `Crash logs (${logs.length})`),
        missing,
        el(
          "p",
          { class: "muted" },
          "The last lines of container instances which failed, stored when konmon saw them end: they outlive the next restart and the Pod.",
        ),
        logs.map((c, i) =>
          el(
            "details",
            { open: i === opened, "data-crash": i === opened ? "1" : null },
            el(
              "summary",
              {},
              el("span", { class: c.reason === "OOMKilled" ? "level-CRIT" : "level-WARN" }, c.reason || "Error"),
              ` (exit ${c.exitCode}) · ${c.container}`,
              c.restartCount ? ` · restart ${c.restartCount}` : "",
              c.finishedAt ? el("span", { class: "muted", title: c.finishedAt }, ` · ${ago(c.finishedAt)}`) : null,
            ),
            c.error
              ? el("p", { class: "muted" }, c.error)
              : [
                  el("pre", { class: "logs" }, c.logs || "(no log lines)"),
                  el(
                    "button",
                    {
                      onclick: () =>
                        saveFile(c.logs, `${o.name}_${c.container}_restart${c.restartCount}.log`, "text/plain"),
                    },
                    "download",
                  ),
                ],
          ),
        ),
      );
      if (crash) {
        // A reload or Back does not jump again.
        const p = new URLSearchParams(location.hash.split("?")[1] || "");
        p.delete("crash");
        history.replaceState(null, "", location.hash.split("?")[0] + (p.size ? "?" + p : ""));
        const target = missing ? box : box.querySelector("[data-crash]");
        const header = document.querySelector("header");
        const offset = getComputedStyle(header).position === "sticky" ? header.offsetHeight + 8 : 8;
        window.scrollTo({ top: window.scrollY + target.getBoundingClientRect().top - offset });
      }
    })
    // Not shown (404) or an older database: nothing.
    .catch(() => {});
  return box;
}

// workloadCrashes: the stored crash logs of the Pods of a workload (also
// of deleted ones), the newest 50; nothing if crash logs are not shown or
// there are none.
function workloadCrashes(o, kind) {
  const box = el("div", {});
  crashLogsOn()
    .then((on) =>
      on
        ? api(
            "/api/crashlogs?" +
              new URLSearchParams({ namespace: o.namespace, owner: `${kind}/${o.name}`, limit: "51" }),
          )
        : [],
    )
    .then((rows) => {
      if (!rows.length) return;
      fill(
        box,
        el("h2", {}, `Crashes of its Pods (${rows.length > 50 ? "newest 50" : rows.length})`),
        el(
          "p",
          { class: "muted" },
          "Container instances which failed, with stored last log lines (also of deleted Pods): a click on the Pod shows them. ",
          el(
            "a",
            { href: hashFor("crashes", [], new URLSearchParams({ namespace: o.namespace })) },
            "All of the namespace",
          ),
        ),
        localTable(crashColumns(false), rows.slice(0, 50), "finishedAt", "desc"),
      );
    })
    // Not shown or not readable: nothing.
    .catch(() => {});
  return box;
}

// secretDataBox: the stored versions of the data of a Secret (konmon run
// --secrets-age-recipient), newest first: with konmon web
// --secrets-age-identity their keys, how they changed and, on a click,
// a value; else only when the data changed. Nothing if none is stored.
function secretDataBox(o) {
  const token = routing;
  const box = el("div", {});
  const base = `/api/objects/${encodeURIComponent(o.uid)}/secretdata`;
  api(base)
    .then((d) => {
      if (token !== routing || !d.versions.length) return;
      const more = d.truncated ? " (newest)" : "";
      if (!d.decrypt) {
        fill(
          box,
          el(
            "h2",
            {},
            `Data (${d.versions.length}${more} stored ${d.versions.length === 1 ? "version" : "versions"}, encrypted)`,
          ),
          el(
            "p",
            { class: "muted" },
            "konmon run stored the data encrypted when it changed. To see the keys and values, start konmon web with --secrets-age-identity FILE (the private key).",
          ),
          localTable(
            [
              {
                key: "observedAt",
                label: "Stored",
                value: (v) => v.observedAt,
                cell: (v) => el("td", { title: v.observedAt }, ago(v.observedAt)),
              },
              { key: "resourceVersion", label: "Resource version", value: (v) => v.resourceVersion },
            ],
            d.versions,
            "observedAt",
            "desc",
          ),
        );
        return;
      }
      // Open: the newest which could be decrypted.
      const opened = d.versions.findIndex((v) => !v.error);
      fill(
        box,
        el("h2", {}, `Data (${d.versions.length}${more} ${d.versions.length === 1 ? "version" : "versions"})`),
        el(
          "p",
          { class: "muted" },
          "Stored encrypted by konmon run when the data changed, decrypted here with your identity. Values are shown on a click only.",
        ),
        d.versions.map((v, i) =>
          el(
            "details",
            { open: i === opened },
            el(
              "summary",
              {},
              el("span", { title: v.observedAt }, ago(v.observedAt)),
              el("span", { class: "muted" }, ` · version ${v.resourceVersion}`),
              " · ",
              secretChanges(v),
            ),
            v.error ? el("p", { class: "error" }, v.error) : secretKeyTable(base, v),
          ),
        ),
      );
    })
    .catch((err) => {
      if (token === routing) fill(box, el("h2", {}, "Data"), el("p", { class: "error" }, err.message));
    });
  return box;
}

// secretChanges: what changed in a version against the one before.
function secretChanges(v) {
  if (v.error) return el("span", { class: "level-WARN" }, "not decrypted");
  const keys = v.keys ?? [];
  const added = keys.filter((k) => k.change === "added").map((k) => k.name);
  const changed = keys.filter((k) => k.change === "changed").map((k) => k.name);
  const parts = [];
  if (changed.length) parts.push(`changed: ${changed.join(", ")}`);
  if (added.length) parts.push(`added: ${added.join(", ")}`);
  if (v.removed?.length) parts.push(`removed: ${v.removed.join(", ")}`);
  // The oldest, only the type changed, or the one before was not decrypted.
  return parts.length ? parts.join(" · ") : `${keys.length} ${keys.length === 1 ? "key" : "keys"}, ${v.type}`;
}

// secretKeyTable: the keys of a version with their size; a click shows a
// value (read one by one, dropped on hide).
function secretKeyTable(base, v) {
  const url = (k) => `${base}/${encodeURIComponent(v.resourceVersion)}?` + new URLSearchParams({ key: k.name });
  if (!v.keys?.length) return el("p", { class: "muted" }, "No keys: the data is empty.");
  return el(
    "div",
    { class: "table-wrap" },
    el(
      "table",
      {},
      el("thead", {}, el("tr", {}, el("th", {}, "Key"), el("th", {}, "Size"), el("th", {}, "Value"))),
      el(
        "tbody",
        {},
        v.keys.map((k) => {
          const cell = el("td", {});
          // The value, in a row of its own: a long one does not widen the table.
          const valueRow = el(
            "tr",
            { class: "secret-value-row", hidden: true },
            el("td", { colspan: "3", class: "wrap secret-value-cell" }),
          );
          const hide = () => {
            valueRow.hidden = true;
            fill(valueRow.firstChild);
            fill(cell, el("button", { onclick: show }, "show"));
          };
          async function show() {
            fill(cell, el("span", { class: "muted" }, "decrypting…"));
            try {
              const r = await api(url(k));
              fill(
                valueRow.firstChild,
                el("pre", { class: "logs secret-value" }, r.value),
                r.base64 ? el("span", { class: "muted" }, "binary, shown as base64 ") : null,
                el(
                  "button",
                  {
                    onclick: async (e) => {
                      try {
                        await navigator.clipboard.writeText(r.value);
                        e.target.textContent = "copied";
                      } catch {
                        e.target.textContent = "copy failed";
                      }
                    },
                  },
                  "copy",
                ),
              );
              valueRow.hidden = false;
              fill(cell, el("button", { onclick: hide }, "hide"));
            } catch (err) {
              fill(cell, el("span", { class: "error" }, err.message), el("button", { onclick: show }, "retry"));
            }
          }
          hide();
          return [
            el(
              "tr",
              {},
              el(
                "td",
                { class: "wrap" },
                k.name,
                k.change
                  ? el("span", { class: k.change === "added" ? "muted" : "level-WARN" }, ` (${k.change})`)
                  : null,
                secretKeyInfo(k),
              ),
              el("td", { class: "nowrap" }, `${k.size} B${k.binary ? ", binary" : ""}`),
              cell,
            ),
            valueRow,
          ];
        }),
      ),
    ),
  );
}

// secretKeyInfo: what konmon web read from a value without showing it:
// certificates (subject, issuer, expiry), the type of a private key, the
// registries of a docker config.
function secretKeyInfo(k) {
  // expiry: "expires DATE (in …)", marked when expired or within 30 days.
  const expiry = (t, title) => {
    const left = new Date(t) - Date.now();
    const cls = left < 0 ? "level-CRIT" : left < 30 * 86400e3 ? "level-WARN" : "muted";
    return el("span", { class: cls, title }, `${left < 0 ? "expired" : "expires"} ${t.slice(0, 10)} (${ago(t)})`);
  };
  const lines = (k.certs ?? []).map((c) => {
    return el(
      "div",
      { class: "secret-info" },
      `${c.isCA ? "CA certificate" : "certificate"} ${c.subject || "(no subject)"}`,
      c.issuer && c.issuer !== c.subject ? `, issued by ${c.issuer}` : c.issuer ? ", self-signed" : "",
      c.dnsNames?.length ? `, for ${c.dnsNames.join(", ")}` : "",
      " · ",
      expiry(c.notAfter, `valid ${c.notBefore} to ${c.notAfter}`),
    );
  });
  if (k.moreCerts)
    lines.push(
      el(
        "div",
        { class: "secret-info" },
        `and ${k.moreCerts} more ${k.moreCerts === 1 ? "certificate" : "certificates"}, the earliest `,
        expiry(k.moreExpire),
      ),
    );
  if (k.privateKey) lines.push(el("div", { class: "secret-info" }, k.privateKey.toLowerCase()));
  if (k.registries?.length) lines.push(el("div", { class: "secret-info" }, `registries: ${k.registries.join(", ")}`));
  return lines;
}
