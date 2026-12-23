# Using konmon

```console
# Watch the cluster of the current kubeconfig context.
konmon run --db konmon.db

# Send alerts, with a cluster label.
konmon run --db konmon.db --cluster-name prod --alertmanager-url http://alertmanager:9093

# Only some namespaces (comma-separated, glob patterns allowed).
konmon run --db konmon.db -n my-app,'team-*'

# Ad hoc, like check-conditions: list everything once and print findings,
# critical and warning; info (best practice, never alerts) is hidden unless
# --min-severity info.
# Exit code 1: warning or critical findings (or any finding of a named check);
# 2: some types could not be listed; 3: konmon could not check.
konmon check --context prod
konmon check pod-evicted -n my-app              # a named check shows and fails (exit 1) on its info findings too
konmon orphaned -n my-app                       # resources created by hand, not in git (= konmon check orphaned)
konmon check -n 'my-app-*' --min-severity info  # one app, also best practice
konmon check conditions 'pod-*'                 # only some checks (and the types they need)
konmon check -o json | jq '.findings[] | select(.severity == "critical")'
konmon check -o wide                            # resource.group (widgets.example.com), as in ignore rules
konmon orphaned --group=false                   # each object, not one line per Helm release

# Again and again, like check-conditions forever / while.
konmon check --repeat --interval 30s
konmon check --while StillProvisioning && music   # until no warning or critical finding matches
konmon check --while . --timeout 15m              # until healthy; exit 3 on timeout

# Before draining a node: would a PodDisruptionBudget make the drain hang?
# Also Pods on NODE selected by two budgets (they cannot be evicted at all).
konmon check pdb-blocks-drain pod-multiple-pdbs \
    --check-param pdb-blocks-drain.node=NODE --check-param pod-multiple-pdbs.node=NODE \
  && kubectl drain NODE --ignore-daemonsets --delete-emptydir-data
# Wait until no budget blocks (e.g. Pods still starting after an update).
konmon check pdb-blocks-drain --check-param pdb-blocks-drain.node=NODE --while . --timeout 10m \
  && kubectl drain NODE --ignore-daemonsets --delete-emptydir-data

# What is wrong now? What was wrong two hours ago?
konmon findings --db konmon.db
konmon findings --db konmon.db --at 2h
konmon findings --db konmon.db --at 2026-10-24T03:00:00Z
konmon findings --db konmon.db -n my-app --min-severity crit -o json
konmon findings --db konmon.db -o wide                    # resource.group, as in ignore rules

# What happened to one object?
konmon history --db konmon.db -n kube-system pods/coredns-6799fbcd5-abcde
konmon history --db konmon.db machines.cluster.x-k8s.io/my-machine --since 24h

# Browse it all in a web browser: http://127.0.0.1:8090
konmon web --db konmon.db
```

`konmon run -n` looks only into these namespaces: objects outside of them are not stored and not checked, so a check cannot read them either (cluster-scoped objects are always looked into, and `--exclude-namespace` still applies). konmon watches all namespaces either way, so `-n` does not change the permissions it needs. `konmon check -n` works differently: it only filters the findings (see [below](#coming-from-check-conditions)).

`findings` and `history` read the database while `konmon run` writes to it (SQLite WAL mode); they never create a database, so a wrong `--db` is an error, not an empty history. Use `sqlite3` for anything else. The JSON functions of SQLite work on the `object` column:

```sql
SELECT namespace, name, json_extract(object, '$.status.phase')
FROM objects WHERE resource = 'pods' AND deleted_at IS NULL;
```

Times are stored as Unix milliseconds.

## Web UI

`konmon web` serves a web UI for the database on http://127.0.0.1:8090 (`--listen`): In a cluster, `konmon run --web-listen` serves the same UI from the monitor, see [deploy](deploy.md#web-ui). API requests slower than a second are logged (path, query and duration), also inside `konmon run --web-listen`.

- On a phone (narrower than 600 px) the navigation is behind a menu button and wide tables scroll sideways inside their box.
- **Find object** (the box in the header; `/` on pages without their own search): objects by name, namespace or kind as you type, the name itself first, and the open findings (not ignored) which match like on the Findings page; Enter or the arrow keys open one; links list all on Objects and on Findings.
- **Colours**: the select in the header chooses light, dark or the system setting (remembered in the browser).
- **Help** (`?` in the header, or the key `?`): what the levels mean, what each page shows, and how fresh the data is (live inside `konmon run --web-listen`, else as old as the database).
- **Overview** (the start page): on an empty database, how to fill it; else first the busy namespaces of the last hour (findings opened, containers terminated), each linking to its namespace page; the open findings by level and the worst checks, Pods with problems, the Nodes with the most requested, nearly full or filling volumes and the number of changes, each linking to its page; a chart of the open findings (WARN and above) of the last day or week, a click on it showing the findings open at that time; and what the database recorded since when (hours of usage, volume samples, ...), which tells why a page is still empty.
- **Namespaces**: per namespace the open findings by level, the changes of the last day (status-only changes included) and the number of objects, the most alarming first.
- **A namespace** (a click on its name on Namespaces, `#/namespace/NAME?since=1h`): one screen for an incident: its open findings (WARN and above, those new in the window marked), its workloads with healthy Pods, problems and restarts, the Pods with a container terminated in the window, the events and the changes (not of status only) of the last hour, 6 hours, day or week, its volumes, and its ResourceQuotas (used against hard); each links to the full page.
- **Findings**: open now, open at a point in time ("what was wrong at 03:00?"; the input is local time, the URL has `at=` in UTC or as a duration ago like `at=2h`; ignore rules apply as of that time; before the first data konmon says so), or also those resolved in the last day, week or month, with their level, check, object and message. Filter by level (WARN and above by default, like the CLI), check, namespace and resource, search all columns, and sort by any column. With `--config`, findings that ignore rules match are marked and hidden unless "ignored" is ticked. "First seen" shows only what is new (the last hour, day or 7 days). Findings of the conditions check show what the condition history of the last day says, like `konmon triage`: likely real (Ready went bad right after), possibly normal for this type, possibly informational (the reason as tooltip). "by check" shows one row per check with the number of findings per level. The column "Opened (7d)" counts how often a finding was opened in the 7 days before, with a strip of the 7 days and a tick per hour it was opened in when more than once: a finding which comes and goes flaps (all the time, or in one burst). Each finding offers ignore rules from narrow to wide, like `konmon triage`, with the number of open findings each would hide, to copy into the config file.
- **Pods**: like `kubectl get pods -A`, sortable: status as kubectl shows it (CrashLoopBackOff, Init:1/2, Evicted, Terminating, ...), ready containers (sidecars included), restarts (like kubectl: of init containers only while the Pod initializes), the last termination (OOMKilled with exit code and time), the workload (the Deployment, not its ReplicaSet), node and age, the newest termination first; a restart around a reboot of the node which konmon saw is marked as such; the ones with problems on request. "by workload" shows one row per workload (the bare Pods of a namespace together): its Pods, how many are healthy (running and ready, or completed), problems, restarts, the last termination and the number of Nodes; a click on the number lists exactly its Pods (`owner=Kind/name`, `owner=-` for those without a workload).
- **Events** ("by object" collapses the events of one object within a minute into one row, expandable): what happened in the cluster in the last 15 minutes to 7 days or in a time window (local time), newest first; every row links to the events of its namespace 15 minutes before and after it: condition changes (not the conditions an object had when konmon first saw it, unless ticked), findings opened and resolved (WARN and above by default; those of ignore rules on request), changes of objects with their changed fields (not those of status only; the diff is on the Changes page and the object page), deletions (konmon does not store Kubernetes Events). With more than 2000 events of a kind, the list says from when on it is complete and links to the older ones; the changes of objects are cut on their own when there are many (or many of status only), with a note. Each finding links to the events of its namespace in the 30 minutes before it was first seen.
- **Changes**: every stored change of an object in the last hour, 6 hours, day, week or month or in a time window (local time), newest first, each linking to the events 15 minutes before and after it, like a `git log` of the cluster: the changed fields (`spec.replicas`; a list counts as one field) and a diff on a click. Changes of status only (heartbeats, timestamps) and the revision konmon stored when it first saw an object are hidden unless ticked. Filter by type, namespace (optionally with the cluster-scoped objects) and search words. Each finding links to the changes in its namespace and of cluster-scoped objects in the 30 minutes before it was first seen, new objects included: what changed before it broke? Deletions are not listed (the object pages show them).
- **Resources**: requests against the observed use, per namespace and per container, with the requests `suggest-requests` would suggest, what they free (+: what they add) for all Pods of a workload, and a `kubectl set resources` command to copy for Deployments, StatefulSets, DaemonSets, ReplicaSets and CronJobs. A container without a request counts with its limit (as Kubernetes does). The namespace sums leave out Jobs, CronJobs and init containers, and add use only where there is a request; a sum without any such container, and "freed" before a container has enough data for a suggestion, stays empty (unknown, not 0). No command for a suggested request above the container's limit, for bare Pods, Jobs and Argo Rollouts (edit the pod template; a Rollout with `workloadRef` shows the requests of its Deployment). Under the CPU and memory numbers a sparkline shows the use over the window (CPU the average, memory the highest per step of an hour or more, 4 hours for 7 days; the request dashed when it is in reach): growing, steady, or a spike?
- **Volumes**: the PVCs with the usage of their volumes (space and inodes, from the hourly samples konmon run stores when a check uses volume-stats), the growth per day and the day they are full at that growth, the fullest first; like `konmon volumes --db`. Volumes on a node's filesystem (local-path) are marked: their numbers are the node's disk. PVCs which are not mounted are listed on request. "chart" (and the page of a PVC) draws the used space of the last 3 days against the capacity. The charts of a volume (on the Volumes page and the PVC page) also show the inodes used when the kubelet reports them: a volume can run out of inodes with space left.
- **Search** (the last entry "Full-text search for …" of the header search; Enter there opens the first object of the list, or the Search page when the list is not there yet): everything konmon stored, case-insensitive, every word must match (`"a phrase"` as one word): the objects as they are now with their content (also deleted ones; Secrets without their data; not the copy in `kubectl.kubernetes.io/last-applied-configuration`), the findings (also resolved ones) and the condition changes, each with the text around the match and where it is (`spec.containers[0].image`); filter by namespace and kind (`Pod`, case-insensitive). There is no index: one search runs at a time, it reads the database (tens of milliseconds for thousands of objects), so it runs on Enter, not while typing.
- **Crashes** (only when crash logs are shown, see [crash logs](deploy.md#crash-logs)): the container instances which failed and whose last lines `konmon run --store-crash-logs` stored, newest first, also of deleted Pods: when, namespace, Pod, container, reason (OOMKilled marked), exit code, restart and whether the lines could be read; filter by namespace and reason, search. The list does not show the lines: a click on the Pod opens its page at that crash log.
- **Images**: the images of the Pods which are not finished (also of init and ephemeral containers; names normalized, `nginx` is `docker.io/library/nginx:latest`), with their Pods, workloads and the registry digests the kubelets report; images without a tag or with `latest`, and names which run as several different images (usually a tag pushed again), are marked. Image IDs without a registry digest (images loaded onto nodes) are counted apart.
- **Objects**: the stored objects of a type, a namespace, search words (each a part of the name, namespace or kind), a label selector (`app=web,tier!=db`) or a text anywhere in the stored object (case-sensitive, also in managedFields: a ConfigMap name, an image, an IP: "which objects mention X?"), also deleted ones; sorted by the server, 2000 at a time. `/` jumps to the search box of a page.
- **A Deployment**: its rollouts, the ReplicaSets by revision (also deleted ones konmon stored; older ones are gone with revisionHistoryLimit) with their images and what changed in the pod template from the revision before.
- **A Pod** (its object page): a line like `kubectl get pod -o wide` (phase with the reason of an evicted or failed Pod, terminating since, its Node linked, IP, QoS class, priority, started) and its containers like `kubectl describe pod` shows them first: init, sidecar or main, state now (running since, waiting reason, terminated with exit code), ready, restarts, the last termination, image, requests and limits. With `konmon web --logs` (in `konmon run`: `--web-logs`) "Logs" shows the last 200, 1000 or 5000 lines of a container (by default the one which failed, else the first main one), of its current or previous instance, optionally with the time of each line (tick "timestamps"), with a filter and a download; konmon does not store logs, it reads them from the cluster when the section is opened (at most 1 MiB, the newest part), so a deleted Pod has none. `konmon web` reads them with the kubeconfig (`--kubeconfig`, `--context`) and its permissions (`get` on `pods` and `pods/log`); the Pod there must be the stored one (the same UID), so a database of another cluster shows no logs. `--logs` needs a loopback `--listen`. Then open findings of `pod-container-restarts` (the previous instance, which ended; crash loops too) and `container-memory-near-limit` link to the logs of their container, and the Pods table of a workload links to the logs of each Pod (`#/object/<uid>?logs=<container>&previous=1` opens the section). A workload's page lists "Crashes of its Pods" (the newest 50, also of deleted Pods; crash logs stored by konmon v0.1.101 or older have no workload and show only on the Crashes page). With `konmon run --store-crash-logs` "Crash logs" lists the stored last lines of its container instances which failed (reason, exit code, restart, when), also for a deleted Pod, see [crash logs](deploy.md#crash-logs). **A Deployment, StatefulSet or DaemonSet** starts with a status line (ready, updated, available of desired; the conditions which are not as they should be, like ProgressDeadlineExceeded); **a Job** with running, succeeded and failed Pods of the completions and whether it is complete or failed; **an Argo Rollout** like a Deployment with its phase and canary step (aborted or degraded marked); **a HorizontalPodAutoscaler** with its replicas now and wanted within min and max (marked at max), each metric against its target and what it scales; **a CronJob** with its schedule, suspended, running Jobs, when it last started one and when one last succeeded.
- **A workload** (the object page of a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob or Argo Rollout): its Pods with status and restarts, the open findings of it and its Pods, and the use of its containers against their requests, with charts of the hourly CPU (average and highest) and memory (highest) of the last 7 days against the request and the limit. A StatefulSet lists the PVCs of its volumeClaimTemplates (`<template>-<name>-<ordinal>`) with size, used and free; those whose Pod is not stored (an ordinal left after a scale-down, or the StatefulSet deleted) are marked: they still cost storage. "Selected by" on the page of a workload or a Pod lists the Services, PodDisruptionBudgets and NetworkPolicies of its namespace whose selector matches its Pods (for a workload the labels of its pod template, not labels its controller adds like `pod-template-hash`), and the HorizontalPodAutoscalers which scale it; a Deployment or StatefulSet with 2 or more replicas (the minReplicas of its autoscaler) no PodDisruptionBudget covers is pointed out, as the check `workload-pdb-missing` judges it: a node drain may evict all its Pods at once; several budgets selecting the same Pods are marked: their evictions fail. An Argo Rollout with `workloadRef` is matched with the pod template of its Deployment. **An Ingress**: its rules (host, path) with the Service (linked) and port each sends to; a Service or port which does not exist is marked. **A PersistentVolumeClaim or PersistentVolume** starts with a line: phase (not Bound marked), the bound PV or the claim (linked both ways), class, access modes, requested and actual size, reclaim policy. **A Service**: a line with its type, cluster IP (or headless), external addresses (a LoadBalancer without an address yet marked) and session affinity, the Pods its selector matches, and its ports: each port and target port with the container ports it reaches in the Pods it selects (not finished ones) (a named target port no Pod has is marked: connection refused). "Referenced by" lists the stored Ingresses of its namespace whose backends name it (host, path and port), the HTTPRoutes and GRPCRoutes (of any namespace; from another one it needs a ReferenceGrant) whose backends name it, and the webhook configurations and APIServices whose service it is: what breaks when it is down (not webhooks called by URL). **An HTTPRoute or GRPCRoute**: its hostnames, the Gateways (in a mesh Services) it attaches to (linked) with the conditions their controllers wrote (not Accepted or ResolvedRefs, or PartiallyInvalid, marked), its backends per rule (Services linked, one which is not stored or has no port noted; a rule without backends shown) with weights. **A Gateway**: its class (linked), addresses, its conditions which are not True, and listeners with port, protocol, hostname, TLS certificates (Secrets linked), attached routes and conditions not as they should be. **An APIService**: the group/version it serves, locally or by a Service (linked). **A PodDisruptionBudget**: a line with its healthy Pods of the expected, how many are needed and how many disruptions are allowed (none marked: evictions of healthy Pods are refused, a node drain waits), why the controller cannot compute the budget (like SyncFailed), min available or max unavailable, and the Pods its selector matches (an empty selector: all of the namespace). **A NetworkPolicy**: the Pods it applies to, those its podSelector matches (an empty one: all of the namespace; finished Pods too; most network plugins do not enforce policies for Pods with hostNetwork). **A ServiceAccount**: "Roles bound to it" lists the RoleBindings (of all namespaces) and ClusterRoleBindings which grant it a role: by its name, its user name, or a group it is in (`system:serviceaccounts`, `system:serviceaccounts:<namespace>`, `system:authenticated`, listed last), the role linked; bindings in namespaces konmon does not look into (`-n`, `--exclude-namespace`) are not known. **A RoleBinding or ClusterRoleBinding**: the role it grants (one which is not stored marked: the binding grants nothing) and its subjects, ServiceAccounts linked. **A Role or ClusterRole**: "Bound by" lists the bindings which grant it (for a Role the RoleBindings of its namespace, for a ClusterRole also those of all namespaces and the ClusterRoleBindings) with their subjects: who can do what it allows; for a ClusterRole also the ClusterRoles whose aggregationRule selects it (like `admin`, `edit`, `view`): who is bound to them has its rules too (only direct aggregation; bindings in namespaces konmon does not look into are not known). **A CustomResourceDefinition**: the kind and resource it defines, its scope, how many of its objects konmon stores (linked to the Objects page), its versions (served, storage, deprecated with the warning); versions in `status.storedVersions` other than the storage version are pointed out (marked when no longer served): objects may still be stored in them, and before a version can be removed every object must be rewritten (storage migration) and the version removed from `status.storedVersions`. The count covers the namespaces konmon looks into. **A ResourceQuota**: each resource used against hard, fullest first (marked at 90%, more at 100% or above: an object or request which needs more is refused; a spec.hard the quota controller has not taken over yet is shown next to it), and its scopes; the namespace page shows its quotas the same way. **A LimitRange**: per type and resource min, max and the max limit/request ratio, for containers the default request and limit one without them gets. **A ValidatingWebhookConfiguration or MutatingWebhookConfiguration**: each webhook with the Service it calls (linked) or its URL, what it intercepts (operations, groups and versions, resources, scope, an exact match policy; namespace and object selectors, match conditions), what a failure does (Fail: the requests are refused while it cannot be reached), timeout, side effects and reinvocation. Every object page lists read-only kubectl commands to copy (get, describe, events, logs; rollout status and history for workloads, the Pods and top of a Node, the Jobs of a CronJob's namespace) and starts with links to its sections; "Conditions now" shows the conditions it has now (those not as they should be first, for types like Ready or MemoryPressure); in diffs the changed part of a changed line is marked; the revision list says what each of the newest 50 changed (the fields, or status only); a Node page lists the Pods on it (problems first, then by requested memory) and under "Drain" what `kubectl drain` would do: the command with the flags it needs (`--ignore-daemonsets`, `--delete-emptydir-data`, `--force`), the open findings of `pdb-blocks-drain` and `node-loss-capacity` for it (budgets which make it hang, Pods which fit on no other Node; as of the last check run, `konmon drain-check NODE` checks now), the Pods without a controller or whose DaemonSet is gone (evicted only with `--force`, nothing recreates them) and the emptyDir data deleted; the current object and every revision can be copied or downloaded as YAML.
- **A ConfigMap, Secret, PersistentVolumeClaim or ServiceAccount**: "Used by" lists the stored workloads of its namespace and the Pods without an owner which reference it, and how (env, envFrom, a volume, imagePullSecrets, serviceAccountName, a volumeClaimTemplate of a StatefulSet; for a Secret also CSI volumes, ServiceAccounts and the tls of Ingresses): what does a change of it affect? For a Secret whose data konmon run stores encrypted (`--secrets-age-recipient`), "Data" lists the stored versions: with `konmon web --secrets-age-identity` their keys, what changed, the certificates (subject, issuer, expiry), private key types and docker registries in them, and the values on a click, else only when it changed (see [Secrets, encrypted](deploy.md#secrets-encrypted)). For a ConfigMap, the keys a workload references (env from data, volume items from data or binaryData; not optional ones, not of finished Pods) which it does not have are marked: a new or restarted container does not start (CreateContainerConfigError), the volume cannot be mounted (FailedMount).
- **A StorageClass**: "Used by" lists the PVCs and PVs of the class in all namespaces (by `storageClassName`; not those of the deprecated annotation `volume.beta.kubernetes.io/storage-class`, nor PVCs without a class which get the default one).
- **A PriorityClass**: "Used by" lists the workloads in all namespaces whose Pods run with it (`priorityClassName` of the pod template; Pods without a listed workload too; not workloads which get it as the global default or from a webhook).
- **Nodes**: every Node with the CPU and memory its scheduled Pods request against what it can allocate, its Pods, readiness and the other conditions which are not healthy, unschedulable, taints, kubelet version (several versions are pointed out) and the last reboot konmon saw.
- **A Node** (its object page): the CPU and memory its scheduled Pods request against what it can allocate, its roles, whether it is cordoned, its taints, the kubelet version, its Pods, and the reboots konmon saw.
- **An object**: its owners (ownerReferences) and the objects it owns, its findings, a timeline of its condition changes, findings opened and resolved, revisions, creation and deletion, the newest 200 stored revisions as diffs to the revision before or to another of them (without `resourceVersion`, `managedFields` and `generation`), the object as it was at a time with what changed since, and its current YAML (to copy or download).
- **Types**: all stored types with their number of objects.

The header shows the open findings by level, the number of objects, the last evaluation and the database file (its full path and the konmon version in the tooltip); on a narrow screen the part after the levels is cut with …. On a phone (600px wide or less) the filters of Findings, Pods, Events and Changes are folded under "Filters" (open when one is set), and their rows are cards with each value under its column's name, sorted with a select. A namespace chosen on a page with a namespace filter (Findings, Pods, Events, Changes, Resources, Volumes, Objects) stays when you switch between them with the navigation; the chip in the header shows it and clears it. "auto-refresh" in the header (remembered by the browser) loads the page again every 30 seconds, keeping its filters and scroll position; not on object pages, for a time in the past, in a hidden tab, or while you type in a field or have something open (an ignore rule, a diff, more rows). A banner warns when konmon run has neither stored a change nor evaluated an open finding for 15 minutes: then it is probably not running, and the data is old (in a quiet cluster without findings this can be normal). The filters are part of the URL, so a view can be bookmarked or shared. Like `findings`, it only reads the database, also while `konmon run` writes it, and does not talk to the cluster, except for logs with `--logs` (a database in a read-only directory is opened as an immutable copy: fine for a copy, not for the database of a running `konmon run`). It answers only requests to localhost (the Host header), so other web sites cannot read it through DNS rebinding. Another `--listen` address serves the UI without authentication to everyone who can reach it.

### JSON API

The pages read a JSON API on the same address, also usable with `curl` and `jq` (read-only, GET; times are RFC3339, durations Go durations like `24h` or `168h`, not `7d`; the default windows: events 1h, changes 24h, usage 168h):

| Path | What | Parameters |
|---|---|---|
| `/api/overview` | the start page in one response | |
| `/api/summary` | open findings by level, objects, types, last evaluation and write | |
| `/api/findings` | open findings | `since` (also resolved since then), `at` (open at a time, or a duration ago), `uids` (comma-separated), `q` (words in the fields the Findings page searches; leaves out ignored ones), `limit` |
| `/api/findings/history` | open findings per level over time, 60 steps | `since` (default 24h) |
| `/api/findings/{id}/rules` | ignore rules for a finding, with the open findings each hides | |
| `/api/evidence` | what the condition history says about open findings of the conditions check, by finding id (like triage) | |
| `/api/objects` | stored objects without content | `resource` (resource.group), `namespace`, `q`, `labels`, `contains`, `deleted=1`, `sort` (also `match`: the name equal to the last word of `q` first, then names starting with it), `dir`, `limit` |
| `/api/objects/{uid}` | an object: YAML, findings, condition changes, revisions | |
| `/api/objects/{uid}/revisions/{rv}` | a revision with a diff to the one before | `base` (another resourceVersion) |
| `/api/objects/{uid}/at` | the object as it was | `t` |
| `/api/objects/{uid}/related` | owners and owned objects | |
| `/api/objects/{uid}/usedby` | the workloads and Pods (without an owner) which reference a ConfigMap, Secret, PVC or ServiceAccount, and how | |
| `/api/objects/{uid}/bindings` | the RoleBindings and ClusterRoleBindings which grant a role to a ServiceAccount, and how they name it | |
| `/api/objects/{uid}/boundby` | the bindings which grant a Role or ClusterRole, with their subjects, and the ClusterRoles it is aggregated into | |
| `/api/quotas` | the ResourceQuotas of a namespace, each resource used against hard | `namespace` (required) |
| `/api/objects/{uid}/referencedby` | the Ingresses, routes, webhook configurations and APIServices which call a Service, and how | |
| `/api/objects/{uid}/volumes` | the PVCs of a StatefulSet's volumeClaimTemplates with the usage of their volumes, and whether the Pod of their ordinal is stored | |
| `/api/objects/{uid}/selectedby` | the Services, PodDisruptionBudgets and NetworkPolicies which select the Pods of a workload or a Pod, and the autoscalers which scale it | |
| `/api/objects/{uid}/revisionpaths` | the fields each of the newest revisions changed, newest first | `limit` (at most 50) |
| `/api/objects/{uid}/rollouts` | the revisions of a Deployment | |
| `/api/changes` | stored changes, newest first | `since`, `from`, `until`, `resource`, `namespace`, `cluster=1`, `q`, `status=1`, `first=1`, `before` (cursor `next`), `limit` |
| `/api/events` | condition changes, findings opened and resolved, changes of objects, deletions | `since`, `from`, `until`, `namespace`, `initial=1`, `ignored=1`, `changes=0` |
| `/api/pods` | Pods like kubectl get pods | `namespace`, `node`, `owner` (Kind/name), `selector` |
| `/api/nodes`, `/api/nodes/{name}` | Nodes with requests and allocatable | |
| `/api/nodes/{name}/drain` | the Pods on a Node and what `kubectl drain` does with each: evict, skip, delete (finished) or unmanaged, the flags it needs, emptyDir volumes | |
| `/api/objects/{uid}/logs` | the last `lines` (200, at most 5000) lines of the logs of `container` (default: the failed one, else the first main one) of a live Pod, `previous=1` of its previous instance, `timestamps=1` with the time of each line, read from the cluster, with the containers of the Pod now; only with `--logs` / `--web-logs` | `container`, `previous`, `lines`, `timestamps` |
| `/api/objects/{uid}/crashlogs` | the stored crash logs of a Pod (`konmon run --store-crash-logs`), newest first; inside `konmon run` only with `--web-logs` | |
| `/api/crashlogs` | the stored crash logs of all Pods (`?namespace=`, `?owner=Kind/name` with namespace: of the Pods of a workload or of their direct controller, `?limit=`, default 500, at most 5000), newest first, without their lines (`hasLogs`; the Pod's endpoint above has them); inside `konmon run` only with `--web-logs` | |
| `/api/objects/{uid}/secretdata` | the stored versions of the data of a Secret (`konmon run --secrets-age-recipient`), newest first: when; with `konmon web --secrets-age-identity` also its keys with size, what changed, and the certificates (public parts), PEM private key types and docker config registries in their values (never values) | |
| `/api/objects/{uid}/secretdata/{rv}` | the value of one key (`?key=`) of a stored version, decrypted; only with `konmon web --secrets-age-identity` | |
| `/api/search` | full-text search: `?q=` words (all must match, case-insensitive, `"a phrase"` as one, at least 3 characters), `?namespace=`, `?kind=`, `?limit=` per group (default 50, at most 500); objects (also deleted), findings (also resolved) and condition changes, each with a snippet around the match (and its path in the object) | |
| `/api/namespaces` | findings, changes and objects per namespace | |
| `/api/usage` | requests against use per container, suggestions | `since`, `namespace`, `minHours`, `spark=1` (per container up to 42 points, an hour or more each, of CPU millicores and memory MiB, -1 without data) |
| `/api/usage/series` | the hourly use of one container | `namespace`, `kind`, `workload`, `container`, `since` |
| `/api/volumes` | PVCs with usage and growth | |
| `/api/volumes/series` | the hourly samples of one volume, 3 days, with inodes when the kubelet reports them | `namespace`, `pvc` |
| `/api/images` | images of the running Pods | |
| `/api/resources` | stored types with their number of objects | |

```console
# The open critical findings of a namespace, as text.
curl -s 'http://127.0.0.1:8090/api/findings' | jq -r '.findings[] | select(.level == "CRIT" and .namespace == "shop") | "\(.name): \(.message)"'
# What changed in the last 10 minutes, without status-only changes.
curl -s 'http://127.0.0.1:8090/api/changes?since=10m' | jq -r '.changes[] | "\(.observedAt) \(.resource)/\(.name): \(.paths // [] | join(", "))"'
```

The API is not versioned yet: fields may change between releases.

Example `history` output:

```
kustomizations.kustomize.toolkit.fluxcd.io flux-system/infra uid=10cb7e5c-… first seen 2026-10-24 15:48:41
  2026-10-24 15:49:11  condition Ready=Unknown Progressing "Reconciliation in progress" [lastTransitionTime 2026-10-24 15:49:10]
  2026-10-24 15:49:19  finding opened:   flux-system kustomizations infra Condition Ready=Unknown Progressing: Reconciliation in progress (9s) [conditions]
  2026-10-24 15:49:20  condition Ready=True ReconciliationSucceeded "Applied revision: released@sha1:ad79e3d…" [lastTransitionTime 2026-10-24 15:49:20]
  2026-10-24 15:49:29  finding resolved: flux-system kustomizations infra Condition Ready=Unknown Progressing: Reconciliation in progress (19s) [conditions]
```



## Draining a Node

`konmon drain-check NODE` tells whether draining the Node (for an upgrade, or losing it) interrupts the workload. It lists the cluster once and runs two checks for that Node:

- `pdb-blocks-drain`: PodDisruptionBudgets which make `kubectl drain` hang (the eviction API refuses with 429 and drain retries forever).
- `node-loss-capacity`: Pods which fit on no other Node. konmon takes the Node away and places its Pods (not those of DaemonSets, static Pods or Pods without a controller) one by one on the other Nodes, like the scheduler: requests and free Pod slots per Node (not in total: 10 free CPUs on five Nodes do not take a Pod which requests 4), taints, nodeSelector and node affinity, the node affinity of bound PersistentVolumes (local and zonal volumes), required Pod (anti-)affinity and topology spread constraints.

```console
$ konmon drain-check worker-3
PodDisruptionBudgets: ok
Room for its Pods on the other Nodes:
  WARN    nodes worker-3 losing this Node (drain, upgrade, failure) leaves 2 Pods unscheduled: data/db-0 (the PersistentVolume of its claim data-db-0 (bound to this Node) allows no other Node), app/web-1 (its topology spread constraint (kubernetes.io/hostname, DoNotSchedule) rules out every other Node) [node-loss-capacity]

Draining worker-3 is not safe: Pods stay unscheduled.
```

Exit code 0 if the drain is safe, 1 if not, 2 if not everything could be listed, 3 if konmon could not check. Nothing is changed in the cluster.

`node-loss-capacity` also runs in `konmon check` and `konmon run` for every Node, not only the largest: the cluster must survive the loss of any one. It stays quiet about what a new Node fixes when there is a cluster autoscaler (a lack of CPU, memory or Pod slots; anti-affinity and spread per hostname), and in a cluster with one Node for workloads. The simulation is an approximation (no preemption, no host ports, no scoring), see the header of [node-loss-capacity.ts](../checks/node-loss-capacity.ts).

## Volume usage

`konmon volumes` shows how full the volumes of PersistentVolumeClaims are, the fullest first (by free space or free inodes in percent, whichever is lower), and the total:

```console
$ konmon volumes
NAMESPACE  PVC              NODE    SIZE    USED    FREE    FREE%  INODES FREE%
db         data-pg-0        node-2  20.0Gi  18.9Gi  1.1Gi   5%     71%
loki       storage-0        node-1  50.0Gi  31.2Gi  18.8Gi  37%    96%
app        cache (node fs)  node-1  98.3Gi  60.1Gi  38.2Gi  38%    88%
Total      2 volumes                70.0Gi  50.1Gi  19.9Gi  28%
(node fs): a directory on the node's filesystem; the numbers are the node's disk, not in the total.
No numbers (not mounted): 1 PVC: db/data-pg-1
```

- The numbers come from the kubelets, like those of [`pvc-almost-full`](checks.md) (`list` on `nodes`, `get` on `nodes/proxy`), so only mounted volumes have them. FREE% is like `df`: free / (used + free), space reserved for root does not count as free; it is rounded down.
- Volumes of local-path and OpenEBS LocalPV hostpath are marked `(node fs)`: they are directories on the node's disk, and their numbers are the node's. They are not added to the total, which would count the same disk several times. This needs `list` on PersistentVolumes. Other provisioners which hand out directories of one share (e.g. nfs-subdir-external-provisioner) report the whole share for each PVC, and are counted in the total.
- If a kubelet cannot be asked, konmon warns, and the PVCs without numbers may be mounted there; if none can be asked, it fails. Nodes left out by `--volume-stats-node-selector` (virtual kubelets) are not asked: their PVCs show up as not mounted.
- Below the volumes, the disks of the Nodes, from the same kubelet summaries: `root` is the kubelet's filesystem (where local-path volumes and container logs live), `image` the one of the container images if it is a separate filesystem. The check `node-disk-almost-full` warns when one stays above 85%. Not shown with `-n`.
- `--db konmon.db` reads the numbers from the database of `konmon run` instead of asking the kubelets, so it needs no `nodes/proxy`; it adds the growth: GROWTH/DAY and FULL (the day the volume is full at that growth; only for steady growth, see `ctx.volumeStats` in [checks](checks.md)), a line through the hourly samples of the last 3 days, after a day of them. `--sort full` puts the volumes which are full soonest first. In a cluster: `kubectl -n konmon exec deploy/konmon -- /konmon volumes --db /data/konmon.db --sort full`. Node disks are not stored.
- `-n` selects namespaces (glob patterns allowed), `-o json` prints everything, with bytes.
- `--min-free 20%` shows only volumes and node disks with less free space or inodes (also with `-o json`), for scripts and CI: exit code 1 if there is one, 2 if there is none but not everything could be checked (a kubelet could not be asked, a volume without numbers, no Node matched), 3 if konmon could not check (for any error of `konmon volumes`, also without `--min-free`).

## Certificates

`konmon certs` lists the certificates and tokens of the cluster, the soonest expiring first:

```console
$ konmon certs
EXPIRES           LEFT  NAMESPACE    OBJECT                                                         WHAT                                 SUBJECT
2027-01-20 03:55  43d   vaultwarden  Certificate/vaultwarden-tls                                    Secret vaultwarden-tls               vault.example.com
2027-02-21 21:31  75d   -            ValidatingWebhookConfiguration/cnpg-validating-webhook-config  5 CA bundles                         CN=cnpg-webhook-service.cnpg-system.svc
2027-11-24 06:07  351d  -            CustomResourceDefinition/clusters.cluster.x-k8s.io (+12 more)  CA bundle of the conversion webhook  CN=capi-webhook-service-cert (CA)
```

- cert-manager Certificates (`status.notAfter`; a Ready condition which is not True is shown; one which is not issued yet is not listed, its Secret is), the CA bundles of admission webhooks, APIServices and CRD conversion webhooks, and the certificates and tokens in Secrets: TLS Secrets, CA bundles, kubeconfigs (client certificates, tokens, CAs), Argo CD clusters and JWTs with an expiry time, as found by [`secret-credential-expires-soon`](checks.md). The certificate of a listed cert-manager Certificate is not listed again from its Secret (`tls.crt`, `tls-combined.pem`; `ca.crt` is), as are Helm release and service account token Secrets. Of Secrets only the expiry times, subjects and issuers are kept; without `list` on secrets konmon warns and lists the rest. Certificates in ConfigMaps (CA bundles, `kube-root-ca.crt`, trust-manager targets) are listed too; a ConfigMap copied into many namespaces is one row, `(+N more)` (in JSON, `objects` lists all copies as `namespace/name`). Publicly trusted certificates (the roots of the Mozilla trust store and the CAs they issue) are left out of Secrets and ConfigMaps. Every other certificate is listed, also an old CA left in a bundle after a rotation, which the checks do not report, so `--within` may list more than the checks alert on.
- The same certificate in the CA bundles of several webhooks or CRDs of one kind is one row (`-o json`: `name` is the first object, all are in `objects`, and `whats` says where: "object: CA bundle of webhook x").
- `-n` selects namespaces (glob patterns allowed); with it the CA bundles, which are cluster-scoped, are left out. `-o json` prints everything.
- `--within 30d` (or `12h`) lists only those which expire within that time or have expired, for scripts and CI: exit code 1 if there is one, 2 if there is none but something could not be listed, 3 if konmon could not check.
- The checks `certificate-expires-soon`, `ca-bundle-expires-soon` and `secret-credential-expires-soon` alert on them, and `configmap-certificate-expires-soon` on the certificates in ConfigMaps (CA bundles like `kube-root-ca.crt` and those of trust-manager; a ConfigMap copied into many namespaces once). In a bundle, the private CAs count, grouped by subject (a rotation is quiet): the group which expires first; publicly trusted certificates (the roots of the Mozilla trust store and the CAs they issue) only if there is nothing else. So a private CA mixed into a public trust store (trust-manager `useDefaultCAs`) is reported, also next to a root which only a distribution ships. All use the same thresholds: warning once 75% of the lifetime has passed and at most 30 days are left, critical once 85% has passed and at most 7 days are left, or when expired. Change them for all at once, e.g. `--check-param '*-expires-soon.warningPercent=80'`.

## Suggesting resource requests

`konmon run` samples the CPU and memory use of every container from the metrics API (`metrics.k8s.io`, served by metrics-server; k3s ships it) once a minute (`--usage-interval`, 0 disables it; then disable `container-memory-near-limit` too, which checks the latest sample). It keeps one row per workload, container and hour: the number of samples, the CPU sum and maximum, and the memory maximum. Rows are pruned with `--retention`. Pods count for their workload: a ReplicaSet's for its Deployment (or Argo Rollout), a CronJob's Jobs for the CronJob. Namespaces konmon does not look into (`-n`, `--exclude-namespace`) are not sampled.

`konmon suggest-requests` turns that into requests:

```console
$ konmon suggest-requests --db konmon.db -n monitoring
NAMESPACE   WORKLOAD                     CONTAINER         DATA  CPU REQ  CPU P  CPU MAX  -> CPU  MEM REQ  MEM PEAK  -> MEM
monitoring  Deployment/victoria-metrics  victoria-metrics  168h  100m     40m    53m      40m     256Mi    561Mi     645Mi
monitoring  Deployment/reloader          reloader          168h  -        1m     2m       5m      -        28Mi      32Mi
```

- **CPU request** = the 95th percentile (`--cpu-percentile`) of the hourly average CPU use, rounded up to 5m. The rare peak (CPU MAX) is what the unused CPU of the node is for; a CPU limit is never suggested (see the check `container-cpu-limit`).
- **Memory request** = the highest memory use seen (working set) plus 15% (`--memory-headroom`), rounded up to 1Mi. Memory cannot be borrowed back like CPU, so the peak counts.
- **DATA** is the number of hours with samples. Workloads with less than `--min-hours` (24) get no suggestion. Use a window (`--since`, default `168h`) which contains the real load: a week covers the weekly pattern, a nightly job needs nights.
- `-o yaml` prints a `resources:` snippet per container, `-o json` everything.
- `--live 30m` samples the cluster itself for that long instead of reading a database (`--live-interval`, default 15s; one bucket per minute): for a cluster where `konmon run` does not run. Short windows miss daily peaks. Ctrl-C ends sampling early and still prints the suggestions.
- Jobs and CronJobs have data only while they run: for them `--min-hours` applies to the span from the first to the last run.

## Coming from check-conditions


konmon contains all checks of [check-conditions](https://github.com/guettli/check-conditions): the `conditions` check with its polarity tables and ignore list, `deletion-timestamp` and `pod-container-restarts`. Run `konmon check` where you ran `check-conditions all`:

| check-conditions | konmon |
|---|---|
| `all` | `check` |
| `forever` | `check --repeat` |
| `while REGEX` | `check --while REGEX` |
| `-s/--sleep 15s` | `--interval 15s` |
| `-t/--timeout 5m` | `--timeout 5m` (exit code 3, check-conditions: 3) |
| `--name` | `--name` |
| `-n`, `--exclude-namespace` | same (glob patterns, comma-separated) |
| `--pod-start-grace 1m` | `--check-param conditions.podStartGraceSeconds=60` |
| `--pod-restart-warn-count 20` | `--check-param pod-container-restarts.restarts=20` (0: `--disable-check pod-container-restarts`) |
| `--warn-deletion-older-than 1h` | `--check-param deletion-timestamp.olderThanSeconds=3600` (0: `--disable-check deletion-timestamp`) |
| `--ignore-condition-regex 'pods X=False Y .*'` | `--ignore-finding-regex 'conditions pods \S+ Condition (\S+/)?X(/\S+)?=False Y'`, or better a rule in the [config file](config.md) |
| `--ignore-condition-younger-than`, `--ignore-condition-older-than` | `--ignore-younger-than`, `--ignore-older-than` (all findings with a start time, not only conditions) |
| `--retry-count 5` | `--retry-count 5`: network errors before the first successful run; later runs of `--repeat` and `--while` retry forever |
| `-v/--verbose` | `--log-level debug` |
| `logs` | not ported: use `kubectl logs` |

`--ignore-finding-regex` is matched against `check resource namespace/name message`, for example `conditions pods default/web-1 Condition Ready=False PodFailed: …`. Condition types with the same status, reason and message are one finding (`Condition Failed/FailureTarget=True …`), so a regex for one type has to allow the others, and it hides the whole finding. `--while` tries each type on its own too, so `--while Failed=True` matches that finding. The age of a finding of several types is the age of the oldest.

Differences:

- `--while` ends only after a run which could list everything: during an API server restart it goes on.
- `-n` filters the findings; konmon still lists all namespaces, so a check can see objects in other namespaces (a Gateway of an HTTPRoute). If you may only read some namespaces (a Role, no ClusterRole), `konmon check -n my-ns` lists each type which it may not list in all namespaces in `my-ns` only, like check-conditions (namespace names, not glob patterns; a namespace of `-n` which you may not read is named and skipped). A check which then needs objects of another namespace (the Gateway of an HTTPRoute in `gateway-system`) cannot check that object: it is listed under "Not checked because resource … is only listed in namespace …", and is neither a finding nor changes the exit code.
- A false positive is fixed in a [config file](config.md) (`konmon triage`), not with a regex.
- konmon has more checks: `konmon checks list`. `konmon check conditions deletion-timestamp pod-container-restarts` runs only the ones of check-conditions.
