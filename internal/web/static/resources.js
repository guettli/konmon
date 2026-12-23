"use strict";

function cores(v) {
  if (v === undefined || v === null || v < 0) return "";
  if (v > 0 && v < 0.0005) return "<1m"; // not a measured 0
  return v >= 1 ? `${+v.toFixed(2)}` : `${Math.round(v * 1000)}m`;
}

function bytes(v) {
  if (v === undefined || v === null || v < 0) return "";
  const gi = v / 2 ** 30;
  return gi >= 1 ? `${+gi.toFixed(1)}Gi` : `${Math.ceil(v / 2 ** 20)}Mi`;
}

// savings: what the suggestion frees (positive) or adds (negative) for all
// replicas; undefined without a request or a suggestion.
function savings(c, req, sug) {
  if (!c.enough || req < 0 || sug < 0) return undefined;
  return (req - sug) * c.replicas;
}

async function viewResources(params) {
  const token = routing;
  const since = params.get("since") || "168h",
    minHours = params.get("minHours") || "24";
  const data = await api(
    `/api/usage?since=${encodeURIComponent(since)}&minHours=${encodeURIComponent(minHours)}&spark=1`,
  );
  if (token !== routing) return;
  const all = data.containers.map((c) => ({
    ...c,
    cpuSave: savings(c, c.cpuRequestCores, c.suggestCpuCores),
    memSave: savings(c, c.memoryRequestBytes, c.suggestMemoryBytes),
    _class: c.enough ? "" : "resolved",
  }));
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const render = (p) => {
    const ns = p.get("namespace") || "",
      q = p.get("q") || "";
    const update = (u) => setParams(u, render);
    // Per namespace, for all Pods: requested, used and freed, each only
    // over containers which run all the time (no Jobs, no init containers)
    // and have a request of that resource. A sum stays undefined (an empty
    // cell, sorted last) without such a container, freed without one which
    // has a suggestion (less than minHours of data): unknown is not 0.
    const plus = (a, b) => (a === undefined ? 0 : a) + b;
    const byNs = new Map();
    for (const c of all) {
      const n = byNs.get(c.namespace) || {
        namespace: c.namespace,
        containers: 0,
        noRequest: 0,
        // Containers with a request, and of them those with a suggestion.
        cpuN: 0,
        cpuSaveN: 0,
        memN: 0,
        memSaveN: 0,
      };
      n.containers++;
      if (c.cpuRequestCores < 0 || c.memoryRequestBytes < 0) n.noRequest++;
      byNs.set(c.namespace, n);
      if (c.batch || c.init) continue;
      if (c.cpuRequestCores >= 0) {
        n.cpuN++;
        n.cpuReq = plus(n.cpuReq, c.cpuRequestCores * c.replicas);
        n.cpuUse = plus(n.cpuUse, c.cpuPercentile * c.replicas);
        if (c.cpuSave !== undefined) {
          n.cpuSaveN++;
          n.cpuSave = plus(n.cpuSave, c.cpuSave);
        }
      }
      if (c.memoryRequestBytes >= 0) {
        n.memN++;
        n.memReq = plus(n.memReq, c.memoryRequestBytes * c.replicas);
        n.memUse = plus(n.memUse, c.memoryPeak * c.replicas);
        if (c.memSave !== undefined) {
          n.memSaveN++;
          n.memSave = plus(n.memSave, c.memSave);
        }
      }
    }
    // unknown: the tooltip of an empty sum.
    const noRequest = "no container which runs all the time has a request";
    const noSuggestion = `no suggestion yet: no container with a request has ${data.minHours}h of data`;
    const unknown = (v, why, title) => (v === undefined ? why : title);
    // freedTitle: why freed is empty, or of how many containers it is.
    const freedTitle = (save, have, all) =>
      all === 0
        ? noRequest
        : save === undefined
          ? noSuggestion
          : `+ means more is needed${have < all ? `; of ${have} of the ${all} containers with a request (the others have no suggestion yet)` : ""}`;
    const signed = (v, f) => (v === undefined ? "" : v < 0 ? "+" + f(-v) : f(v));
    const nsColumns = [
      {
        key: "namespace",
        label: "Namespace",
        value: (n) => n.namespace,
        cell: (n) =>
          el(
            "td",
            {},
            el(
              "a",
              {
                href: "#",
                onclick: (e) => {
                  e.preventDefault();
                  update({ namespace: n.namespace });
                },
              },
              n.namespace,
            ),
          ),
      },
      { key: "containers", label: "Containers", value: (n) => n.containers },
      { key: "noRequest", label: "Without request", value: (n) => n.noRequest },
      {
        key: "cpuReq",
        label: "CPU requested",
        value: (n) => n.cpuReq,
        cell: (n) => el("td", { title: unknown(n.cpuReq, noRequest) }, cores(n.cpuReq)),
      },
      {
        key: "cpuUse",
        label: "CPU used",
        value: (n) => n.cpuUse,
        cell: (n) =>
          el("td", { title: unknown(n.cpuUse, noRequest, "Sum of the per-Pod p95 × Pods") }, cores(n.cpuUse)),
      },
      {
        key: "cpuSave",
        label: "CPU freed",
        value: (n) => n.cpuSave,
        cell: (n) => el("td", { title: freedTitle(n.cpuSave, n.cpuSaveN, n.cpuN) }, signed(n.cpuSave, cores)),
      },
      {
        key: "memReq",
        label: "Memory requested",
        value: (n) => n.memReq,
        cell: (n) => el("td", { title: unknown(n.memReq, noRequest) }, bytes(n.memReq)),
      },
      {
        key: "memUse",
        label: "Memory used",
        value: (n) => n.memUse,
        cell: (n) =>
          el("td", { title: unknown(n.memUse, noRequest, "Sum of the per-Pod peaks × Pods") }, bytes(n.memUse)),
      },
      {
        key: "memSave",
        label: "Memory freed",
        value: (n) => n.memSave,
        cell: (n) => el("td", { title: freedTitle(n.memSave, n.memSaveN, n.memN) }, signed(n.memSave, bytes)),
      },
    ];
    const rows = all.filter(
      (c) => (!ns || c.namespace === ns) && matchesSearch([c.namespace, c.kind, c.workload, c.container], q),
    );
    const columns = [
      { key: "namespace", label: "Namespace", value: (c) => c.namespace, cell: (c) => namespaceCell(c.namespace) },
      {
        key: "workload",
        label: "Workload",
        value: (c) => `${c.kind}/${c.workload}`,
        cell: (c) =>
          el(
            "td",
            { class: "wrap" },
            objectLink(c.uid, `${c.kind}/${c.workload}`),
            el(
              "div",
              { class: "muted" },
              `${c.sidecar ? "sidecar" : c.init ? "init container" : "container"} ${c.container}`,
              c.template ? `, template of ${c.template}` : "",
              c.requestFromLimit ? ", request = limit" : "",
            ),
          ),
      },
      { key: "replicas", label: "Pods", value: (c) => c.replicas },
      {
        key: "hours",
        label: "Data",
        value: (c) => c.hours,
        cell: (c) =>
          el(
            "td",
            {
              class: "nowrap",
              title:
                (c.batch ? "Hours with runs; the span from the first to the last run counts. " : "") +
                (c.enough ? "" : `Less than ${data.minHours}h: no suggestion`),
            },
            c.batch ? `${c.hours}h in ${Math.round(c.spanHours)}h` : `${c.hours}h`,
          ),
      },
      {
        key: "cpuReq",
        label: "CPU req",
        value: (c) => c.cpuRequestCores,
        cell: (c) =>
          el("td", {}, c.cpuRequest || (c.cpuRequestCores >= 0 ? `${cores(c.cpuRequestCores)} (limit)` : "-")),
      },
      {
        key: "cpuUse",
        label: "CPU p95 / max",
        value: (c) => c.cpuPercentile,
        cell: (c) =>
          el(
            "td",
            { class: "nowrap" },
            `${cores(c.cpuPercentile)} / ${cores(c.cpuMax)}`,
            c.spark
              ? sparkline(
                  c.spark.cpu.map((m) => (m < 0 ? -1 : m / 1000)),
                  c.cpuRequestCores,
                  "CPU",
                )
              : null,
          ),
      },
      { key: "cpuSug", label: "→ CPU", value: (c) => c.suggestCpuCores, cell: (c) => el("td", {}, c.suggestCpu || "") },
      {
        key: "memReq",
        label: "Memory request",
        value: (c) => c.memoryRequestBytes,
        cell: (c) =>
          el("td", {}, c.memoryRequest || (c.memoryRequestBytes >= 0 ? `${bytes(c.memoryRequestBytes)} (limit)` : "-")),
      },
      {
        key: "memUse",
        label: "Memory peak",
        value: (c) => c.memoryPeak,
        cell: (c) =>
          el(
            "td",
            {},
            bytes(c.memoryPeak),
            c.spark
              ? sparkline(
                  c.spark.memory.map((m) => (m < 0 ? -1 : m * 1048576)),
                  c.memoryRequestBytes,
                  "memory",
                )
              : null,
          ),
      },
      {
        key: "memSug",
        label: "→ Memory",
        value: (c) => c.suggestMemoryBytes,
        cell: (c) => el("td", {}, c.suggestMemory || ""),
      },
      {
        key: "cpuSave",
        label: "CPU freed",
        value: (c) => c.cpuSave,
        cell: (c) =>
          el("td", { title: "(request - suggestion) × Pods; + means more is needed" }, signed(c.cpuSave, cores)),
      },
      {
        key: "memSave",
        label: "Memory freed",
        value: (c) => c.memSave,
        cell: (c) =>
          el("td", { title: "(request - suggestion) × Pods; + means more is needed" }, signed(c.memSave, bytes)),
      },
      {
        key: "command",
        label: "Command",
        value: (c) => c.command || "",
        cell: (c) =>
          el(
            "td",
            {},
            c.command
              ? copyButton(c.command, "copy kubectl")
              : c.aboveLimit
                ? el(
                    "span",
                    {
                      class: "muted",
                      title: "A suggested request is above the container's limit: change the limit too",
                    },
                    "above limit",
                  )
                : c.enough && c.kind === "Rollout"
                  ? el(
                      "span",
                      { class: "muted", title: "kubectl set resources cannot change a Rollout: edit its pod template" },
                      "edit the Rollout",
                    )
                  : c.enough && c.kind === "Job"
                    ? el(
                        "span",
                        {
                          class: "muted",
                          title: "The pod template of a Job cannot be changed: change what creates it",
                        },
                        "Job",
                      )
                    : "",
          ),
      },
    ];
    show(
      el("h1", {}, "Resources"),
      el(
        "p",
        { class: "muted" },
        "Observed use per Pod from the metrics API, suggested requests like ",
        el("span", { class: "mono" }, "konmon suggest-requests"),
        `: CPU = p95 of the hourly averages, memory = peak + 15%. Containers with less than ${data.minHours}h of data get no suggestion. Lowering memory to the peak can cause OOM kills when the load grows; CPU averages hide short spikes.`,
      ),
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Usage of the last",
          select(
            "since",
            since,
            [
              ["24h", "day"],
              ["168h", "7 days"],
              ["720h", "30 days"],
            ],
            (v) => refetch({ since: v }),
          ),
        ),
        el(
          "label",
          {},
          "Data needed",
          select(
            "minHours",
            minHours,
            [
              ["1", "1h"],
              ["24", "24h"],
              ["168", "7 days"],
            ],
            (v) => refetch({ minHours: v }),
          ),
        ),
        ns
          ? el(
              "span",
              {},
              `Namespace ${ns} `,
              el(
                "a",
                {
                  href: "#",
                  onclick: (e) => {
                    e.preventDefault();
                    update({ namespace: null });
                  },
                },
                "all namespaces",
              ),
            )
          : null,
        searchBox(q, "Search workload, container", (v) => update({ q: v })),
      ),
      all.length === 0
        ? el(
            "p",
            { class: "muted" },
            "No usage recorded: konmon run samples the metrics API (metrics-server) every --usage-interval.",
          )
        : null,
      ns ? null : [el("h2", {}, "Namespaces"), localTable(nsColumns, [...byNs.values()], "cpuSave", "desc")],
      el("h2", {}, `Containers (${rows.length})`),
      renderTable(columns, rows, p, (key, dir) => update({ sort: key, dir })),
    );
  };
  render(params);
}
