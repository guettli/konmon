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
    "crashes",
    "Crashes",
    "Only with stored crash logs (konmon run --store-crash-logs): the container instances which failed, also of deleted Pods; the Pod page shows their last log lines.",
  ],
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
  [
    "search",
    "Search",
    "Full-text search over everything stored: objects (their content too, also deleted ones), findings and condition changes. Enter in the header search.",
  ],
];

// helpObjects: what the object page of a kind shows at the top.
const helpObjects = [
  [
    "Pod",
    "A line like kubectl get pod -o wide (phase, Node, IP, QoS, priority); its containers: state, restarts, last termination, image, requests and limits; the Services, PDBs and NetworkPolicies which select it; with konmon web --logs (konmon run --web-logs) the last lines of the logs of a container, read from the cluster.",
  ],
  [
    "Deployment, StatefulSet, DaemonSet, Argo Rollout",
    "Ready, updated and available of desired, conditions not as they should be; its Pods, usage charts; for a Deployment its rollouts; for a StatefulSet its PVCs with their usage; the Services, PDBs, NetworkPolicies and autoscalers which select or scale it.",
  ],
  ["Job, CronJob", "Running, succeeded and failed; the schedule, last run and last success."],
  ["HorizontalPodAutoscaler", "Replicas within min and max, each metric against its target."],
  [
    "Service",
    "Type, cluster IP, external addresses; the Pods it selects and where its ports land in them; the Ingresses, webhooks and APIServices which call it.",
  ],
  [
    "HTTPRoute, GRPCRoute",
    "Its parents (Gateways, in a mesh Services) with whether they accepted it, its backends per rule (Services linked).",
  ],
  ["Gateway", "Its class, addresses, conditions not True, listeners with certificates, attached routes and problems."],
  ["APIService", "The group/version it serves, locally or by a Service (linked)."],
  [
    "PodDisruptionBudget",
    "Healthy of its Pods, how many are needed and how many disruptions are allowed (none marked: evictions of healthy Pods are refused, a node drain waits), why the budget cannot be computed; the Pods it selects.",
  ],
  ["NetworkPolicy", "The Pods it applies to, its podSelector (an empty one: all of the namespace); not its peers."],
  ["Ingress", "Its rules with the Service and port of each, a missing one marked."],
  ["PersistentVolumeClaim, PersistentVolume", "Phase, the bound volume or claim, size; the usage chart."],
  [
    "ConfigMap, Secret, PVC, ServiceAccount",
    "Used by: the workloads which reference it; for a ConfigMap the keys they reference which it does not have.",
  ],
  [
    "ServiceAccount",
    "Roles bound to it: the RoleBindings and ClusterRoleBindings which name it, its namespace's or all ServiceAccounts, or all authenticated users.",
  ],
  ["RoleBinding, ClusterRoleBinding", "The role it grants (a missing one marked) and its subjects."],
  [
    "Role, ClusterRole",
    "Bound by: the bindings which grant it and their subjects; the ClusterRoles it is aggregated into.",
  ],
  [
    "CustomResourceDefinition",
    "What it defines, how many of its objects are stored (linked), its versions; stored versions other than the storage version (to migrate) pointed out.",
  ],
  [
    "ResourceQuota",
    "Each resource used against hard (marked at 90%, more at 100% or above: what needs more is refused), its scopes.",
  ],
  ["LimitRange", "Per type and resource min, max, the max limit/request ratio; the defaults of containers."],
  [
    "Validating-, MutatingWebhookConfiguration",
    "Each webhook: the Service it calls (linked), what it intercepts, whether a failure refuses requests, timeout.",
  ],
  ["StorageClass", "Used by: its PVCs and PVs in all namespaces."],
  ["PriorityClass", "Used by: the workloads whose Pods run with it, in all namespaces."],
  [
    "Node",
    "Requests against allocatable, reboots, its Pods; Drain: the kubectl drain command it needs, what makes it hang, the Pods and emptyDir data it loses.",
  ],
];

const helpLevels = [
  ["CRIT", "Critical: alerts. Something is broken now."],
  [
    "UNKNOWN",
    "A condition whose status is Unknown: whether the object is healthy is not known. It alerts by the severity of the finding.",
  ],
  ["WARN", "Warning: alerts. Something will break or is degraded."],
  [
    "GUESS",
    "A condition of a type konmon does not know whether True or False is healthy for: shown, but it never alerts. 'konmon triage' teaches it.",
  ],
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
      el("h2", {}, "Object pages"),
      el(
        "p",
        {},
        "Every object has a page with its findings, related objects, a timeline and its revisions, and its conditions now if it has any. Some kinds show more at the top:",
      ),
      el(
        "dl",
        { class: "help" },
        helpObjects.flatMap(([kind, text]) => [el("dt", {}, kind), el("dd", {}, text)]),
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
        "The UI only reads: it changes nothing in the cluster or the database. The data of Secrets is stored only encrypted (konmon run --secrets-age-recipient), and shown only by konmon web --secrets-age-identity.",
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
