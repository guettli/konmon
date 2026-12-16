"use strict";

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
      { key: "namespace", label: "Namespace", value: (v) => v.namespace, cell: (v) => namespaceCell(v.namespace) },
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
      {
        key: "chart",
        label: "",
        value: () => "",
        cell: (v) =>
          el(
            "td",
            {},
            v.mounted
              ? el(
                  "button",
                  {
                    onclick: (e) => {
                      const row = e.target.closest("tr");
                      const next = row.nextSibling;
                      if (next && next.classList.contains("diff-row")) {
                        next.remove();
                        return;
                      }
                      row.after(
                        el(
                          "tr",
                          { class: "diff-row" },
                          el(
                            "td",
                            { colspan: "11" },
                            volumeChart(v.namespace, v.pvc, v.nodeFilesystem ? "Used (of the node's disk)" : "Used"),
                          ),
                        ),
                      );
                    },
                  },
                  "chart",
                )
              : null,
          ),
      },
    ];
    const mounted = data.volumes.filter((v) => v.mounted).length;
    show(
      el("h1", {}, "Volumes"),
      el(
        "p",
        { class: "muted" },
        "The usage of the volumes of PersistentVolumeClaims from the kubelets, as konmon run read them (every --volume-stats-interval, kept per hour); the growth is a line through the samples of the last 3 days, full at is when no byte is free at that growth (only for steady growth).",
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
