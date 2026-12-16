"use strict";

let resourcesCache,
  resourcesAt = 0;
async function resources() {
  if (!resourcesCache || Date.now() - resourcesAt > 60000) {
    resourcesCache = await api("/api/resources");
    resourcesAt = Date.now();
  }
  return resourcesCache;
}

let objectsAbort;

async function viewObjects(params) {
  const token = routing;
  const types = await resources();
  const resource = params.get("resource") || "",
    ns = params.get("namespace") || "",
    q = params.get("q") || "";
  const labelSel = params.get("labels") || "",
    contains = params.get("contains") || "";
  const deleted = params.get("deleted") === "1";
  const qs = new URLSearchParams({ limit: "2000" });
  // The server sorts, so a sort covers all objects, not only those shown.
  const serverSort = {
    resource: "resource",
    namespace: "namespace",
    name: "name",
    firstSeen: "first_seen",
    updatedAt: "updated_at",
    deletedAt: "deleted_at",
  };
  if (serverSort[params.get("sort")]) {
    qs.set("sort", serverSort[params.get("sort")]);
    if (params.get("dir") === "desc") qs.set("dir", "desc");
  }
  if (resource) qs.set("resource", resource);
  if (ns) qs.set("namespace", ns);
  if (q) qs.set("q", q);
  if (labelSel) qs.set("labels", labelSel);
  if (contains) qs.set("contains", contains);
  if (deleted) qs.set("deleted", "1");
  // A search with labels or contains reads every object: a new one
  // cancels the one before.
  objectsAbort?.abort();
  objectsAbort = new AbortController();
  let data,
    error = null;
  try {
    data = await api("/api/objects?" + qs, objectsAbort.signal);
  } catch (err) {
    if (err.name === "AbortError") return;
    // Keep the controls, to fix a bad selector.
    data = { objects: [], total: 0 };
    error = err.message;
  }
  if (token !== routing) return;
  const refetch = (u) => {
    setParams(u, () => {});
    route();
  };
  const render = (p) => {
    const columns = [
      { key: "resource", label: "Resource", value: (o) => o.resource, cls: "nowrap" },
      { key: "namespace", label: "Namespace", value: (o) => o.namespace, cell: (o) => namespaceCell(o.namespace) },
      { key: "name", label: "Name", value: (o) => o.name, cell: (o) => el("td", {}, objectLink(o.uid, o.name)) },
      { key: "firstSeen", label: "First seen", value: (o) => o.firstSeen, cell: (o) => timeCell(o.firstSeen) },
      { key: "updatedAt", label: "Changed", value: (o) => o.updatedAt, cell: (o) => timeCell(o.updatedAt) },
      { key: "deletedAt", label: "Deleted", value: (o) => o.deletedAt || "", cell: (o) => timeCell(o.deletedAt) },
    ];
    const rows = data.objects.map((o) => ({ ...o, _class: o.deletedAt ? "resolved" : "" }));
    show(
      el("h1", {}, "Objects"),
      el(
        "div",
        { class: "controls" },
        el(
          "label",
          {},
          "Resource",
          select(
            "resource",
            resource,
            [
              ["", "all"],
              ...types.filter((t) => t.objects > 0 || deleted).map((t) => [t.resource, `${t.resource} (${t.objects})`]),
            ],
            (v) => refetch({ resource: v }),
          ),
        ),
        el(
          "label",
          {},
          "Namespace",
          el("input", {
            type: "text",
            value: ns,
            placeholder: "all",
            onchange: (e) => refetch({ namespace: e.target.value.trim() }),
          }),
        ),
        searchBox(q, "Search name, namespace, kind", (v) => refetch({ q: v })),
        el(
          "label",
          { title: "A label selector: app=web,tier!=db,env in (a,b),!canary" },
          "Labels",
          el("input", {
            type: "text",
            value: labelSel,
            placeholder: "app=web,tier!=db",
            onchange: (e) => refetch({ labels: e.target.value.trim() }),
          }),
        ),
        el(
          "label",
          {
            title:
              "Text anywhere in the stored object (case-sensitive): a ConfigMap name, an image, an IP. Reads every object: give a type or namespace on big databases.",
          },
          "Contains",
          el("input", {
            type: "text",
            value: contains,
            placeholder: "text in the object",
            onchange: (e) => refetch({ contains: e.target.value }),
          }),
        ),
        el(
          "label",
          {},
          el("input", { type: "checkbox", checked: deleted, onchange: (e) => refetch({ deleted: e.target.checked }) }),
          "deleted",
        ),
      ),
      error ? el("p", { class: "error" }, error) : null,
      el(
        "p",
        { class: "count" },
        data.totalCapped
          ? `${data.objects.length} of more than ${data.total - 1} objects`
          : data.total > data.objects.length
            ? `${data.objects.length} of ${data.total} objects: narrow the type, namespace or search to see the others`
            : `${data.total} objects`,
      ),
      renderTable(columns, rows, p, (key, dir) => refetch({ sort: key, dir })),
    );
  };
  render(params);
}

// timeWindow is the time control of Events and Changes: a preset ("the
// last hour") or a window from/until in local time.
function timeWindow(get, refetch, since, presets) {
  const from = get("from"),
    until = get("until");
  const custom = !!from;
  const sel = select("window", custom ? "custom" : since, [...presets, ["custom", "a time window…"]], (v) => {
    if (v !== "custom") refetch({ since: v, from: null, until: null });
    else {
      // The window of the preset shown, to adjust.
      const units = { m: 60000, h: 3600000 };
      const m = /^(\d+)([mh])$/.exec(since || "1h");
      const end = Date.now();
      const span = m ? Number(m[1]) * units[m[2]] : 3600000;
      refetch({ since: null, from: new Date(end - span).toISOString(), until: new Date(end).toISOString() });
    }
  });
  if (!custom) return el("label", {}, "Last", sel);
  return el(
    "form",
    {
      class: "inline",
      onsubmit: (e) => {
        e.preventDefault();
        const f = e.target.elements.from.value,
          u = e.target.elements.until.value;
        if (f) refetch({ from: new Date(f).toISOString(), until: u ? new Date(u).toISOString() : null });
      },
    },
    sel,
    el("label", {}, "From", el("input", { type: "datetime-local", name: "from", value: localInput(from) })),
    el(
      "label",
      {},
      "until",
      el("input", {
        type: "datetime-local",
        name: "until",
        value: until ? localInput(until) : "",
        title: "Empty: now",
      }),
    ),
    el("button", { type: "submit" }, "Show"),
  );
}

// aroundLink links to the events of a namespace 15 minutes around a time.
function aroundLink(at, namespace) {
  const t = Date.parse(at);
  const p = new URLSearchParams({
    from: new Date(t - 15 * 60000).toISOString(),
    until: new Date(t + 15 * 60000).toISOString(),
  });
  if (namespace) p.set("namespace", namespace);
  return el(
    "a",
    { href: hashFor("events", [], p), title: "The events of the namespace 15 minutes before and after" },
    "±15 min",
  );
}

// changesBefore links to the changes in the namespace of a finding (all
// namespaces for a cluster-scoped object) in the 30 minutes before it was
// first seen.
function changesBefore(f) {
  const t = new Date(f.firstSeen).getTime();
  const p = new URLSearchParams({
    from: new Date(t - 30 * 60000).toISOString(),
    until: new Date(t + 60000).toISOString(),
    status: "1",
    first: "1",
  });
  if (f.namespace) {
    p.set("namespace", f.namespace);
    p.set("cluster", "1");
  }
  const events = new URLSearchParams({ from: p.get("from"), until: p.get("until") });
  if (f.namespace) events.set("namespace", f.namespace);
  return [
    el(
      "a",
      {
        href: hashFor("changes", [], p),
        title:
          "What changed in the 30 minutes before this finding was first seen: in its namespace and of cluster-scoped objects",
      },
      "changes before",
    ),
    " · ",
    el(
      "a",
      {
        href: hashFor("events", [], events),
        title: "Condition changes, findings and deletions in the 30 minutes before this finding was first seen",
      },
      "events before",
    ),
  ];
}

function pathsCell(c) {
  if (c.first) return el("td", { class: "muted" }, "first stored revision");
  if (c.previousPruned) return el("td", { class: "muted" }, "the revision before is pruned (--retention)");
  if (!c.paths || c.paths.length === 0) return el("td", { class: "muted" }, "metadata only");
  const shown = c.paths.slice(0, 4);
  return el(
    "td",
    { class: "msg mono", title: c.paths.join("\n") },
    shown.join(", "),
    c.paths.length > 4 ? ` +${c.paths.length - 4}` : "",
  );
}
