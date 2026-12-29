"use strict";

const workloadResource = {
  Deployment: "deployments.apps",
  StatefulSet: "statefulsets.apps",
  DaemonSet: "daemonsets.apps",
  ReplicaSet: "replicasets.apps",
  Job: "jobs.batch",
  CronJob: "cronjobs.batch",
  Rollout: "rollouts.argoproj.io",
};

// podHealthy: running with all containers ready, or completed.
function podHealthy(p) {
  return (p.status === "Running" && p.ready === p.containers) || p.status === "Completed";
}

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
  const healthy = podHealthy;
  const render = (p) => {
    const q = p.get("q") || "",
      ns = p.get("namespace") || "",
      status = p.get("status") || "",
      node = p.get("node") || "",
      // owner: the Pods of one workload exactly; "-" those without.
      owner = p.get("owner") || "";
    const problems = p.get("problems") === "1";
    const grouped = p.get("group") === "1";
    const update = (u) => setParams(u, render);
    const rows = data
      .filter(
        (x) =>
          (!ns || x.namespace === ns) &&
          (!status || x.status === status) &&
          (!node || x.node === node) &&
          (!owner || (x.owner || "-") === owner) &&
          (!problems || !healthy(x)) &&
          matchesSearch([x.namespace, x.name, x.owner, x.node, x.status, x.lastTermination], q),
      )
      .map((x) => ({ ...x, _class: healthy(x) ? "" : "problem" }));
    const columns = [
      { key: "namespace", label: "Namespace", value: (x) => x.namespace, cell: (x) => namespaceCell(x.namespace) },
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
            {
              class: x.lastTermination?.startsWith("OOMKilled") ? "level-CRIT" : "",
              "data-csv": x.lastTerminatedAt
                ? `${x.lastTermination} ${x.lastTerminatedContainer} ${new Date(x.lastTerminatedAt).toISOString()}`
                : "",
            },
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
      filterBox(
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
          owner
            ? el(
                "span",
                { class: "scope" },
                owner === "-" ? "no workload" : `workload ${owner}`,
                el("button", { type: "button", title: "All workloads", onclick: () => update({ owner: null }) }, "×"),
              )
            : null,
          el(
            "label",
            { title: "One row per workload, with the numbers of its Pods" },
            el("input", {
              type: "checkbox",
              checked: grouped,
              onchange: (e) => update({ group: e.target.checked, sort: null, dir: null }),
            }),
            "by workload",
          ),
          el(
            "label",
            { title: "Not running with all containers ready, and not completed" },
            el("input", {
              type: "checkbox",
              checked: problems,
              onchange: (e) => update({ problems: e.target.checked }),
            }),
            "only problems",
          ),
        ),
        activeFilters(p),
      ),
      el(
        "p",
        { class: "count" },
        grouped ? `${podGroups(rows, healthy).length} workloads, ` : "",
        `${rows.length} Pods`,
        ` (${rows.filter((x) => !healthy(x)).length} with problems)`,
      ),
      grouped
        ? renderTable(
            podGroupColumns((g) => {
              // A new history entry: Back returns to the groups.
              const next = new URLSearchParams(p);
              for (const k of ["group", "sort", "dir"]) next.delete(k);
              next.set("namespace", g.namespace);
              next.set("owner", g.owner || "-");
              location.hash = hashFor("pods", [], next);
            }),
            podGroups(rows, healthy),
            p.get("sort") ? p : new URLSearchParams({ sort: "problems", dir: "desc" }),
            (key, dir) => update({ sort: key, dir }),
          )
        : // The newest termination first: old restarts (a reboot weeks ago) are no news.
          renderTable(
            columns,
            rows,
            p.get("sort") ? p : new URLSearchParams({ sort: "lastTermination", dir: "desc" }),
            (key, dir) => update({ sort: key, dir }),
            { cards: true },
          ),
    );
  };
  render(params);
}

// podGroups: one row per workload (namespace and owner; the bare Pods of a
// namespace together) with the numbers of its Pods.
function podGroups(pods, healthy) {
  const groups = new Map();
  for (const x of pods) {
    const key = x.namespace + "\0" + (x.owner || "");
    let g = groups.get(key);
    if (!g) {
      g = {
        namespace: x.namespace,
        owner: x.owner || "",
        pods: 0,
        healthy: 0,
        problems: 0,
        restarts: 0,
        nodes: new Set(),
        lastTerminatedAt: "",
        lastTermination: "",
      };
      groups.set(key, g);
    }
    g.pods++;
    if (healthy(x)) g.healthy++;
    else g.problems++;
    g.restarts += x.restarts;
    if (x.node) g.nodes.add(x.node);
    if (x.lastTerminatedAt && x.lastTerminatedAt > g.lastTerminatedAt) {
      g.lastTerminatedAt = x.lastTerminatedAt;
      g.lastTermination = x.lastTermination;
    }
  }
  return [...groups.values()].map((g) => ({ ...g, nodes: g.nodes.size, _class: g.problems ? "problem" : "" }));
}

// podGroupColumns: the columns of the grouped Pods; a click on the number
// of Pods lists them.
function podGroupColumns(listPods) {
  return [
    { key: "namespace", label: "Namespace", value: (g) => g.namespace, cell: (g) => namespaceCell(g.namespace) },
    {
      key: "owner",
      label: "Workload",
      value: (g) => g.owner,
      cell: (g) =>
        el(
          "td",
          { class: "wrap" },
          g.owner ? ownerLink(g.namespace, g.owner) : el("span", { class: "muted" }, "no workload"),
        ),
    },
    {
      key: "pods",
      label: "Pods",
      value: (g) => g.pods,
      cell: (g) =>
        el(
          "td",
          {},
          el("a", { href: location.hash, onclick: (e) => (e.preventDefault(), listPods(g)) }, String(g.pods)),
        ),
    },
    {
      key: "healthy",
      label: "Healthy",
      value: (g) => g.healthy / g.pods,
      cell: (g) => el("td", { title: "Running with all containers ready, or completed" }, `${g.healthy}/${g.pods}`),
    },
    {
      key: "problems",
      label: "Problems",
      value: (g) => g.problems,
      cell: (g) => el("td", { class: g.problems ? "level-WARN" : "" }, g.problems ? String(g.problems) : ""),
    },
    { key: "restarts", label: "Restarts", value: (g) => g.restarts },
    {
      key: "lastTermination",
      label: "Last termination",
      value: (g) => g.lastTerminatedAt,
      cell: (g) =>
        el(
          "td",
          {
            class: g.lastTermination.startsWith("OOMKilled") ? "level-CRIT" : "",
            "data-csv": g.lastTerminatedAt ? `${g.lastTermination} ${new Date(g.lastTerminatedAt).toISOString()}` : "",
          },
          g.lastTermination,
          g.lastTerminatedAt ? el("div", { class: "muted", title: g.lastTerminatedAt }, ago(g.lastTerminatedAt)) : null,
        ),
    },
    { key: "nodes", label: "Nodes", value: (g) => g.nodes },
  ];
}
