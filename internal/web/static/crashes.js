"use strict";

// viewCrashes: the stored crash logs of all Pods (konmon run
// --store-crash-logs), newest first, without their logs: the Pod page
// shows them.
async function viewCrashes(params) {
  const token = routing;
  let data;
  try {
    data = await api("/api/crashlogs?limit=5000");
  } catch (e) {
    if (token !== routing) return;
    show(
      el("h1", {}, "Crashes"),
      el("p", { class: "muted" }, e.message),
      el(
        "p",
        { class: "muted" },
        "Crash logs are stored by konmon run --store-crash-logs and shown in konmon run with --web-logs, in konmon web on a loopback address.",
      ),
    );
    return;
  }
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "",
      ns = p.get("namespace") || "",
      reason = p.get("reason") || "";
    const update = (u) => setParams(u, render);
    const rows = data
      .filter(
        (c) =>
          (!ns || c.namespace === ns) &&
          (!reason || (c.reason || "Error") === reason) &&
          matchesSearch([c.namespace, c.pod, c.container, c.reason, c.error], q),
      )
      .map((c) => ({ ...c, _class: c.reason === "OOMKilled" ? "problem" : "" }));
    const columns = crashColumns(true);
    show(
      el("h1", {}, "Crashes"),
      el(
        "p",
        { class: "muted" },
        "The container instances which failed (non-zero exit code or OOMKilled) and whose last log lines konmon run --store-crash-logs read when they ended, newest first, also of deleted Pods. A click on the Pod shows the lines.",
      ),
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
            facetOptions(data, (c) => c.namespace, "all"),
            (v) => update({ namespace: v }),
          ),
        ),
        el(
          "label",
          {},
          "Reason",
          select(
            "reason",
            reason,
            facetOptions(data, (c) => c.reason || "Error", "all"),
            (v) => update({ reason: v }),
          ),
        ),
        searchBox(q, "Search pod, container, reason", (v) => update({ q: v })),
      ),
      el(
        "p",
        { class: "count" },
        `${rows.length} crashes`,
        data.length >= 5000 ? " (of the newest 5000 of all namespaces)" : "",
      ),
      rows.length || data.length
        ? renderTable(
            columns,
            rows,
            p.get("sort") ? p : new URLSearchParams({ sort: "finishedAt", dir: "desc" }),
            (key, dir) => update({ sort: key, dir }),
          )
        : el("p", { class: "muted" }, "No crash logs stored: konmon run stores them only with --store-crash-logs."),
    );
  };
  render(params);
}

// crashColumns: the columns of a list of crash logs (/api/crashlogs), the
// Pod linked to its page at that crash log.
function crashColumns(withNamespace) {
  return [
    {
      key: "finishedAt",
      label: "Ended",
      value: (c) => c.finishedAt || c.fetchedAt,
      cell: (c) => timeCell(c.finishedAt || c.fetchedAt),
    },
    withNamespace
      ? { key: "namespace", label: "Namespace", value: (c) => c.namespace, cell: (c) => namespaceCell(c.namespace) }
      : null,
    {
      key: "pod",
      label: "Pod",
      value: (c) => c.pod,
      cell: (c) =>
        el(
          "td",
          { class: "wrap" },
          el(
            "a",
            {
              href: hashFor("object", [c.uid], new URLSearchParams({ crash: `${c.container}:${c.restartCount}` })),
              title: "The Pod page with its crash logs",
            },
            c.pod,
          ),
        ),
    },
    { key: "container", label: "Container", value: (c) => c.container, cls: "nowrap" },
    {
      key: "reason",
      label: "Reason",
      value: (c) => c.reason || "Error",
      cell: (c) => el("td", { class: c.reason === "OOMKilled" ? "level-CRIT nowrap" : "nowrap" }, c.reason || "Error"),
    },
    { key: "exitCode", label: "Exit", value: (c) => c.exitCode },
    { key: "restartCount", label: "Restart", value: (c) => c.restartCount },
    {
      key: "logs",
      label: "Logs",
      value: (c) => (c.hasLogs ? "stored" : c.error || "none"),
      cell: (c) =>
        el("td", { class: c.hasLogs ? "" : "muted msg" }, c.hasLogs ? "stored" : `not read: ${c.error || "?"}`),
    },
  ].filter(Boolean);
}
