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
