"use strict";

// --- help ---

// helpPages: what each page shows; the order of the navigation.
const helpPages = [
  [
    "overview",
    "Overview",
    "The state of the cluster on one screen: open findings, Pods with problems, busy Nodes, full volumes, open findings over time, and what was recorded since when.",
  ],
  [
    "findings",
    "Findings",
    "What the checks found: open now, at a time in the past, or also resolved ones; with ignore rules to copy into the config file.",
  ],
  [
    "namespaces",
    "Namespaces",
    "Per namespace the open findings, the changes of the last day and the number of objects.",
  ],
  [
    "nodes",
    "Nodes",
    "CPU and memory requested of what the Node can give, Pods, conditions which are not healthy, reboots.",
  ],
  ["pods", "Pods", "All Pods with status, readiness, restarts, last termination, workload, Node and age."],
  ["images", "Images", "The container images in use, with the number of Pods, their workloads and registry digests."],
  [
    "events",
    "Events",
    "What happened in a time window (02:50 to 03:10?): condition changes, findings opened and resolved, changes of objects and deletions.",
  ],
  [
    "changes",
    "Changes",
    "The stored changes of objects in a time window, newest first, with a diff to the revision before; changes of the status only are hidden unless ticked.",
  ],
  [
    "resources",
    "Resources",
    "Requests of the containers against their observed use (metrics-server, sampled by konmon run), with suggested requests and a kubectl command.",
  ],
  [
    "volumes",
    "Volumes",
    "Used space of PersistentVolumeClaims and when they will be full (konmon run reads the kubelets every --volume-stats-interval; needs get on nodes/proxy and a check using volume stats, like pvc-almost-full).",
  ],
  ["objects", "Objects", "All stored objects: search by name, label or content; each has a page with its history."],
  ["types", "Types", "The resource types konmon stores, with the number of objects."],
];

const helpLevels = [
  ["CRIT", "Critical: alerts. Something is broken now."],
  [
    "UNKNOWN",
    "A condition whose status is Unknown: whether the object is healthy is not known. It alerts by the severity of the finding.",
  ],
  ["WARN", "Warning: alerts. Something will break or is degraded."],
  ["INFO", "Best practice: recorded, never alerts, hidden unless the level filter shows it."],
];

async function viewHelp() {
  let s;
  try {
    s = await api("/api/summary");
  } catch (e) {
    s = { error: e.message };
  }
  const freshness = s.error
    ? `The state of the database is not known: ${s.error}`
    : s.live
      ? "This UI runs inside konmon run (--web-listen): the data is live."
      : `This UI reads the database ${s.db}. If it is a copy, the data is as old as the copy; if konmon run writes to it, it is live.`;
  show(
    el("h1", {}, "Help"),
    el(
      "section",
      {},
      el("h2", {}, "Levels"),
      el(
        "dl",
        { class: "help" },
        helpLevels.flatMap(([l, text]) => [el("dt", {}, levelSpan(l)), el("dd", {}, text)]),
      ),
    ),
    el(
      "section",
      {},
      el("h2", {}, "Pages"),
      el(
        "dl",
        { class: "help" },
        helpPages.flatMap(([view, name, text]) => [
          el(
            "dt",
            {},
            el(
              "a",
              {
                href:
                  document.querySelector(`nav a[data-nav="${view}"]`)?.getAttribute("href") ||
                  hashFor(view, [], new URLSearchParams()),
              },
              name,
            ),
          ),
          el("dd", {}, text),
        ]),
      ),
    ),
    el(
      "section",
      {},
      el("h2", {}, "Where the data comes from"),
      el("p", {}, freshness),
      el(
        "p",
        {},
        `konmon run watches the cluster and stores the watched objects, their revisions and conditions, and the findings. Last stored change: ${s.lastWrite ? `${new Date(s.lastWrite).toLocaleString()} (${ago(s.lastWrite, s.now)})` : "never"}; last evaluation of the checks: ${s.lastSeen ? `${new Date(s.lastSeen).toLocaleString()} (${ago(s.lastSeen, s.now)})` : "unknown (no findings)"}.`,
      ),
      el(
        "p",
        {},
        "The UI only reads: it changes nothing in the cluster or the database. The data of Secrets is never stored.",
      ),
      s.version ? el("p", { class: "muted" }, `konmon ${s.version}`) : "",
    ),
    el(
      "section",
      {},
      el("h2", {}, "Keyboard"),
      el(
        "dl",
        { class: "help" },
        el("dt", {}, el("kbd", {}, "/")),
        el("dd", {}, "Jump to the search box of the page."),
        el("dt", {}, el("kbd", {}, "?")),
        el("dd", {}, "This help."),
      ),
    ),
  );
}
