"use strict";

// shareCell is a meter of used of total with the numbers; short: the
// percentage only, the numbers in the tooltip (the Overview card is narrow).
function shareCell(used, total, f, short = false) {
  const pct = total ? Math.round((100 * used) / total) : 0;
  const numbers = `${f(used)} / ${f(total)} (${pct}%)`;
  return el(
    "td",
    { class: "nowrap" + (pct >= 90 ? " level-WARN" : ""), title: short ? numbers : null },
    el("meter", {
      min: "0",
      max: String(total || 1),
      high: String(0.9 * (total || 1)),
      optimum: "0",
      value: String(used),
    }),
    short ? ` ${pct}%` : ` ${numbers}`,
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
            {
              title:
                (n.lastReboot ? `${n.lastReboot}\n` : "") +
                (n.reboots.length ? `${n.reboots.length} reboots seen by konmon` : "none seen by konmon run"),
            },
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
        "Requests of the Pods scheduled on each Node (not finished ones) against what it can allocate; conditions which are not healthy; reboots konmon run saw.",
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
      el("p", { class: "count" }, `${rows.length} Nodes`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "cpu", dir: "desc" }), (key, dir) =>
        update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}
