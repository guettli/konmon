"use strict";

async function viewImages(params) {
  const token = routing;
  const data = await api("/api/images");
  if (token !== routing) return;
  const render = (p) => {
    const q = p.get("q") || "",
      only = p.get("only") || "";
    const update = (u) => setParams(u, render);
    const drift = (i) => i.imageIDs.length > 1;
    const rows = data
      .filter(
        (i) =>
          (only !== "floating" || i.floating) &&
          (only !== "drift" || drift(i)) &&
          matchesSearch([i.image, ...i.workloads], q),
      )
      .map((i) => ({ ...i, _class: i.floating || drift(i) ? "problem" : "" }));
    const columns = [
      {
        key: "repository",
        label: "Repository",
        value: (i) => i.repository,
        cell: (i) => el("td", { class: "wrap mono", title: "As written: " + i.spellings.join(", ") }, i.repository),
      },
      {
        key: "tag",
        label: "Tag",
        value: (i) => i.tag || "",
        cell: (i) =>
          el(
            "td",
            {
              class: "mono" + (i.floating ? " level-WARN" : ""),
              title: i.floating
                ? "No tag or latest: which image runs depends on when the node pulled it"
                : i.digest || "",
            },
            i.digest ? `${i.tag || ""}@${i.digest.slice(0, 19)}…` : i.tag,
          ),
      },
      { key: "pods", label: "Pods", value: (i) => i.pods },
      {
        key: "digests",
        label: "Digests",
        value: (i) => i.imageIDs.length,
        cell: (i) =>
          el(
            "td",
            { class: drift(i) ? "level-WARN" : "", title: i.imageIDs.join("\n") || "not reported yet" },
            String(i.imageIDs.length),
            drift(i) ? " (the same name, different images)" : "",
            i.localIDs
              ? el(
                  "div",
                  { class: "muted", title: "Image IDs without a registry digest: loaded onto the node, not pulled" },
                  `+${i.localIDs} local`,
                )
              : null,
          ),
      },
      {
        key: "workloads",
        label: "Workloads",
        value: (i) => i.workloads.length,
        cell: (i) =>
          el(
            "td",
            { class: "msg" },
            i.workloads.slice(0, 4).map((w, n) => {
              const [ns, owner] = w.split(" ");
              return [n ? ", " : "", ownerLink(ns, owner) || owner, el("span", { class: "muted" }, ` (${ns})`)];
            }),
            i.workloads.length > 4 ? ` and ${i.workloads.length - 4} more` : "",
          ),
      },
    ];
    show(
      el("h1", {}, "Images"),
      el(
        "p",
        { class: "muted" },
        "The images of the Pods which are not finished (names normalized: nginx is docker.io/library/nginx:latest), with the registry digests the kubelets report: more than one for one name means the Pods run different images under it, usually a tag pushed again.",
      ),
      el(
        "div",
        { class: "controls" },
        searchBox(q, "Search image, workload", (v) => update({ q: v })),
        el(
          "label",
          {},
          "Only",
          select(
            "only",
            only,
            [
              ["", "all"],
              ["floating", `no tag or latest (${data.filter((i) => i.floating).length})`],
              ["drift", `several digests (${data.filter(drift).length})`],
            ],
            (v) => update({ only: v }),
          ),
        ),
      ),
      el("p", { class: "count" }, `${rows.length} images`),
      renderTable(columns, rows, p.get("sort") ? p : new URLSearchParams({ sort: "pods", dir: "desc" }), (key, dir) =>
        update({ sort: key, dir }),
      ),
    );
  };
  render(params);
}
