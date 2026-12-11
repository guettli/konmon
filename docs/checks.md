# Checks

## Core checks

Severities are like log levels: `critical` and `warning` findings alert; `info` findings (best practice) never alert, are recorded, and are only printed with `--min-severity info` (or when the check is named, `konmon check orphaned`). An `escalate` rule in the [config file](config.md) can raise a finding which stays open, also info to warning. The table shows the severity of the check; a check may report some findings with another one (`secret-missing`: a missing image pull Secret is info). Disable any of them with `--disable-check`, or replace one with your own file of the same name. A check whose default is `off` is too noisy for most clusters and runs only with `--enable-check NAME` (or when `konmon check NAME` names it).

<!-- BEGIN generated checks table: mise run docs -->

| Check | Severity | Default | Reports | Parameters (`--check-param`) | From |
|---|---|---|---|---|---|
| [`apiserver-not-ready`](../checks/apiserver-not-ready.ts) | critical | on | the API server konmon is connected to when it says it is not ready (/readyz?verbose) |  |  |
| [`webhook-service-unavailable`](../checks/webhook-service-unavailable.ts) | critical | on | admission webhooks whose Service does not exist or has no ready endpoints |  | k8sgpt |
| [`admission-policy-missing`](../checks/admission-policy-missing.ts) | warning | on | ValidatingAdmissionPolicyBindings whose policy does not exist |  | k8sgpt |
| [`ca-bundle-expires-soon`](../checks/ca-bundle-expires-soon.ts) | warning | on | CA bundles which expire soon: the caBundle of admission webhooks, of aggregated APIs (APIService) and of CRD conversion webhooks | `criticalDays=3` `warningDays=14` |  |
| [`certificate-expires-soon`](../checks/certificate-expires-soon.ts) | warning | on | cert-manager Certificates which expire soon (status.notAfter) but should have been renewed: warning within 14 days, critical within 3 days or when expired | `criticalDays=3` `warningDays=14` |  |
| [`conditions`](../checks/conditions.ts) | warning | on | unhealthy entries of status.conditions; a failed Job of a CronJob (and its Pod) only until a newer run succeeded | `podStartGraceSeconds=30` `rules` | check-conditions |
| [`configmap-key-missing`](../checks/configmap-key-missing.ts) | warning | on | Pods which reference a ConfigMap, or a key of it, which does not exist (and is not optional): the container cannot start |  | Popeye |
| [`container-memory-near-limit`](../checks/container-memory-near-limit.ts) | warning | on | containers whose memory use (working set) stays at a share of their memory limit (default 90%) for 15 minutes: at the limit the kernel OOM-kills them unless it can reclaim page cache | `percent=90` | Popeye |
| [`controlplane-lease-stale`](../checks/controlplane-lease-stale.ts) | warning | on | control-plane components whose leader-election Lease in kube-system is not renewed: critical for kube-controller-manager and kube-scheduler, warning for the cloud controller manager and for Leases left behind (not renewed for leftoverHours) | `leftoverHours=24` `staleSeconds=300` |  |
| [`credential-in-configmap`](../checks/credential-in-configmap.ts) | warning | off | ConfigMaps with credentials in plain text, found by their format |  |  |
| [`credential-in-plain-text`](../checks/credential-in-plain-text.ts) | warning | on | credentials in plain text in the containers of Pods and workloads: env values and command line flags with a credential name, and credentials with an unmistakable format in env, args and command |  |  |
| [`cronjob-never-succeeded`](../checks/cronjob-never-succeeded.ts) | warning | on | CronJobs which have run but never succeeded, while their newest Job failed |  | Popeye |
| [`csr-pending`](../checks/csr-pending.ts) | warning | on | CertificateSigningRequests which wait too long: not approved (nor denied) yet, or approved but without a certificate | `olderThanSeconds=300` |  |
| [`deletion-timestamp`](../checks/deletion-timestamp.ts) | warning | on | objects which have been in deletion for too long: usually a finalizer whose controller is gone or failing | `olderThanSeconds=600` | check-conditions |
| [`gateway-references-missing`](../checks/gateway-references-missing.ts) | warning | on | Gateway API objects which reference something that does not exist: a Gateway's GatewayClass, an HTTPRoute's parent Gateway, or an HTTPRoute backend Service (or its port) |  | k8sgpt, Popeye |
| [`helm-release-stuck`](../checks/helm-release-stuck.ts) | warning | on | Helm releases whose newest revision is pending or failed | `pendingSeconds=3600` |  |
| [`hpa-target-missing`](../checks/hpa-target-missing.ts) | warning | on | HorizontalPodAutoscalers whose scale target does not exist |  | k8sgpt, Popeye |
| [`ingress-backend-missing`](../checks/ingress-backend-missing.ts) | warning | on | Ingress backends which point to a Service (or a Service port) which does not exist, and load balancer errors in the Ingress status |  | k8sgpt, Popeye |
| [`ingress-class-missing`](../checks/ingress-class-missing.ts) | warning | on | Ingresses whose ingressClassName names an IngressClass which does not exist, or which name no class at all while there is no default class: no controller serves them |  | k8sgpt |
| [`node-disk-almost-full`](../checks/node-disk-almost-full.ts) | warning | on | Nodes whose disk stays almost full: the kubelet's filesystem (nodefs) or the one of the container images (imagefs, if separate) has used 85% of its space or inodes for 15 minutes, counted like the kubelet does (capacity minus available) | `percent=85` |  |
| [`node-reboots`](../checks/node-reboots.ts) | warning | on | Nodes which reboot again and again: a kernel panic, a watchdog, the out-of-memory killer of the kernel, a failing disk or power supply, or an automatic update which does not finish | `hours=24` `reboots=3` |  |
| [`node-version-skew`](../checks/node-version-skew.ts) | warning | on | Nodes whose kubelet version is outside the version skew policy of Kubernetes (kubernetes.io/releases/version-skew-policy): newer than an API server, or more than three minor versions older than one (two for kubelets before 1.25) |  |  |
| [`pdb-blocks-drain`](../checks/pdb-blocks-drain.ts) | warning | on | PodDisruptionBudgets which make `kubectl drain` hang right now: the eviction API refuses (429) to evict one of their Pods, and drain retries forever | `node=` |  |
| [`pod-container-restarts`](../checks/pod-container-restarts.ts) | warning | on | Pod containers which restarted often and are unhealthy right now | `restarts=5` | check-conditions |
| [`pod-container-waiting`](../checks/pod-container-waiting.ts) | warning | on | containers which cannot start: image pull errors, bad configuration (a missing ConfigMap key, an invalid image name), failing hooks |  | k8sgpt |
| [`pod-multiple-pdbs`](../checks/pod-multiple-pdbs.ts) | warning | on | Pods selected by more than one PodDisruptionBudget: the eviction API refuses to evict them (500), so a node drain fails | `node=` | Popeye |
| [`pv-failed`](../checks/pv-failed.ts) | warning | on | PersistentVolumes in phase Failed: automatic reclamation failed |  | k8sgpt |
| [`pvc-almost-full`](../checks/pvc-almost-full.ts) | warning | on | PersistentVolumeClaims whose volume is almost full: the used space or the used inodes reach a threshold (default 90%) | `percent=90` `sharedFilesystems=false` |  |
| [`pvc-full-soon`](../checks/pvc-full-soon.ts) | warning | on | PersistentVolumeClaims whose volume will be full soon at the growth of the last days: warning within 7 days, critical within 2 days | `criticalDays=2` `warningDays=7` |  |
| [`pvc-not-bound`](../checks/pvc-not-bound.ts) | warning | on | PersistentVolumeClaims which are Lost, or Pending for longer than a grace period | `pendingGraceSeconds=300` | k8sgpt |
| [`pvc-resize-pending`](../checks/pvc-resize-pending.ts) | warning | on | PersistentVolumeClaims whose resize does not finish: more storage is requested (spec.resources.requests.storage) than the volume has (status.capacity.storage) for 15 minutes, and no resize condition says why |  |  |
| [`rancher-token-hashing`](../checks/rancher-token-hashing.ts) | warning | on | a Rancher whose feature token-hashing is off |  |  |
| [`secret-credential-expires-soon`](../checks/secret-credential-expires-soon.ts) | warning | on | certificates and tokens in Secrets which expire soon: TLS Secrets, CA bundles, kubeconfigs (client certificates, tokens and CAs: Cluster API, tools which deploy to another cluster), the credentials of Argo CD clusters, and JWTs with an expiry time | `criticalDays=3` `warningDays=14` |  |
| [`secret-missing`](../checks/secret-missing.ts) | warning | on | Pods which reference a Secret which does not exist (and is not optional): a container which starts (again) cannot get it, or the volume cannot be mounted |  | Popeye |
| [`service-target-port-missing`](../checks/service-target-port-missing.ts) | warning | on | Service ports whose named targetPort is not a port of any Pod the Service selects: the EndpointSlices list those Pods without that port, so traffic to it fails although the Pods are ready |  | Popeye |
| [`service-without-endpoints`](../checks/service-without-endpoints.ts) | warning | on | Services whose Pods exist but none is ready: traffic to them fails |  | k8sgpt |
| [`serviceaccount-missing`](../checks/serviceaccount-missing.ts) | warning | on | workloads whose Pods use a ServiceAccount which does not exist: the Pods cannot be created |  | Popeye |
| [`tls-host-mismatch`](../checks/tls-host-mismatch.ts) | warning | on | hosts of an Ingress, a Gateway listener or a Traefik IngressRoute which the certificate in their TLS Secret does not cover: the server falls back to another (its default) certificate, which clients usually reject |  |  |
| [`workload-not-ready`](../checks/workload-not-ready.ts) | warning | on | StatefulSets and DaemonSets with fewer ready Pods than wanted |  | k8sgpt |
| [`admission-policy-warnings`](../checks/admission-policy-warnings.ts) | info | on | CEL type-check warnings of ValidatingAdmissionPolicies: usually an expression which refers to a field that does not exist |  | k8sgpt |
| [`container-cpu-limit`](../checks/container-cpu-limit.ts) | info | on | containers with a CPU limit: the kernel throttles them (CFS quota) as soon as they use the limit within a scheduling period, even while the node has idle CPU | `allowGuaranteed=false` |  |
| [`container-cpu-request-missing`](../checks/container-cpu-request-missing.ts) | info | on | containers without a CPU request: the scheduler counts them as using no CPU, so a node can be packed with them, and under contention they get the smallest CPU share (2 of 1024) |  |  |
| [`container-image-tag`](../checks/container-image-tag.ts) | info | on | container images without a tag or with the tag "latest": which version runs depends on when the node pulled it |  | Popeye |
| [`container-probes-missing`](../checks/container-probes-missing.ts) | info | off | workloads whose Pods a Service sends traffic to, while the container serving it has no readiness probe: the Service sends traffic as soon as the process starts, before it can answer, and keeps sending it to a process which hangs |  | Popeye |
| [`container-resources-missing`](../checks/container-resources-missing.ts) | info | off | containers without any resource requests or limits: the scheduler cannot place them sensibly and they are evicted first |  | Popeye |
| [`container-resources-strange`](../checks/container-resources-strange.ts) | info | on | resource requests and limits whose value is almost certainly a mistake: 1000 CPU cores, or 1m memory (a thousandth of a byte, instead of 1Mi) | `maxCpu=64` `maxMemory=1Ti` `minCpu=1m` `minMemory=4Mi` |  |
| [`orphaned`](../checks/orphaned.ts) | info | off | resources which neither a controller nor a GitOps tool manages: created by hand (kubectl apply, a plain helm install, the Rancher UI) and not in git | `ignoreNames` `managerAnnotations` `managerLabels` `maxDebugPodAge=2h` `skipKinds` | korphan |
| [`pod-evicted`](../checks/pod-evicted.ts) | info | on | evicted Pods (node pressure, preemption) |  | k8sgpt |
| [`pod-unmanaged`](../checks/pod-unmanaged.ts) | info | on | Pods which no controller manages: they are not recreated when they or their node die |  | Popeye |
| [`pv-released`](../checks/pv-released.ts) | info | on | PersistentVolumes which are Released (their claim was deleted, reclaim policy Retain) or Available (no claim): storage which is paid for and probably forgotten |  | k8sgpt, Popeye |
| [`rbac-binding-dangling`](../checks/rbac-binding-dangling.ts) | info | on | RoleBindings and ClusterRoleBindings which reference a Role or ClusterRole that does not exist |  | Popeye |
| [`selector-matches-no-pods`](../checks/selector-matches-no-pods.ts) | info | on | PodDisruptionBudgets and NetworkPolicies whose pod selector matches no Pod, and NetworkPolicy rules whose namespaceSelector matches no Namespace (the peer allows nothing): usually a typo or a leftover |  | k8sgpt, Popeye |
| [`statefulset-references-missing`](../checks/statefulset-references-missing.ts) | info | on | StatefulSets whose governing Service or the StorageClass of a volumeClaimTemplate does not exist |  | k8sgpt |
| [`storageclass-multiple-default`](../checks/storageclass-multiple-default.ts) | info | on | StorageClasses marked as default when there is more than one: which one a new claim gets is surprising |  | k8sgpt |
| [`suspended`](../checks/suspended.ts) | info | on | suspended CronJobs and Jobs, and cordoned Nodes: often a manual action which was not undone |  | k8sgpt, Popeye |
| [`taint-not-tolerated`](../checks/taint-not-tolerated.ts) | info | off | Node taints (NoSchedule, NoExecute) which no Pod tolerates: only Pods which tolerate all taints (CNI, log and monitoring agents) can be scheduled there, usually a leftover of maintenance or of a removed workload |  | Popeye |
| [`workload-pdb-missing`](../checks/workload-pdb-missing.ts) | info | off | Deployments and StatefulSets with more than one replica which no PodDisruptionBudget covers: a node drain (or a cluster autoscaler) may evict all their Pods at once if they share a Node or several Nodes are drained together |  | Popeye |

<!-- END generated checks table -->

## Writing checks


A check is a TypeScript or JavaScript file. konmon bundles it with esbuild and runs it with [goja](https://github.com/dop251/goja), so no Node.js is needed.

```ts
import { defineCheck } from "konmon";

export default defineCheck({
  name: "ingress-backend-has-endpoints",
  severity: "warning",                        // critical | warning alert; info (best practice) never alerts
  // enabled: false,                          // off by default: needs --enable-check
  match: { resources: ["ingresses.networking.k8s.io"] },
  reads: ["endpointslices.discovery.k8s.io"], // other types this check reads
  params: { minEndpoints: 1 },                // --check-param ingress-backend-has-endpoints.minEndpoints=2
  check(ingress, ctx) {
    const findings = [];
    for (const rule of ingress.spec?.rules ?? []) {
      for (const p of rule.http?.paths ?? []) {
        const svc = p.backend?.service?.name;
        if (!svc) continue;
        const slices = ctx.list("endpointslices.discovery.k8s.io", {
          namespace: ingress.metadata.namespace,
          labels: { "kubernetes.io/service-name": svc },
        });
        const ready = slices.flatMap((s) => s.endpoints ?? []).filter((e) => e.conditions?.ready).length;
        if (ready < ctx.params.minEndpoints) {
          findings.push({ key: svc, message: `backend ${svc} has ${ready} ready endpoints` });
        }
      }
    }
    return findings;
  },
});
```

- `check(obj, ctx)` runs for every object of the `match` types and returns findings: `message` (one line), and optionally `key` (to tell several findings of one object apart), `since` (konmon prints the age), `condition`, `container` and `details` (alert labels and annotations; objects and arrays are written as JSON).
- `ctx.get(resource, namespace, name)` and `ctx.list(resource, {namespace, labels, owner})` read konmon's cache, never the API server. A check may read the types in its `match` and `reads`. Reading a type which is not available throws, so a missing CRD never looks like "no objects"; use `ctx.has(resource)` for optional types. `ctx.resources()` lists the types of the cluster the check may read, including types which are not synced yet (e.g. to see which operators are installed); it returns the same frozen array for all calls of an evaluation, so a check can cache what it derives from it. With `konmon check -n` of a user who may only read some namespaces, a type can be listed in those namespaces only: `ctx.has` is true, but reading it in another namespace (or in all, or by an owner which is not in one of them) throws, and the object is reported as not checked instead of as a finding. A type whose objects `konmon run` does not know yet (its first list has not finished, e.g. a broken conversion webhook) is similar: `ctx.has` returns false, so the check reports what it can without the type, but the findings it reported before for the object stay open until the type is synced; reading the type throws. The same holds for a type whose list and watch calls have failed for 2 minutes (RBAC changed, the API server is overloaded): its objects may be out of date, so a check which compares them with the clock (`controlplane-lease-stale`) does not mistake konmon's outage for one of the cluster; the objects of the type are still checked themselves.
- `forSeconds` in the definition overrides `--for` for a check whose findings are normal for a while (e.g. `workload-not-ready`: 10 minutes). A finding may set its own `severity`.
- `ctx.history.conditions(obj, since)` returns the recorded condition changes (needs `uses: ["history"]`), e.g. to report a condition which flaps.
- `ctx.containerUsage(pod)` returns the use of the containers of a Pod from the metrics API (metrics-server): `{time, containers: {NAME: {cpuCores, memoryBytes}}}`, `memoryBytes` being the working set, which counts for the memory limit. It is `null` if the metrics API has no measurement of the Pod (yet), or only one of an earlier Pod of the same name (needs `uses: ["container-usage"]`). `konmon run` reads it every `--usage-interval` (1m), together with the samples for `suggest-requests`; `konmon check` reads it once (with `-n` only in those namespaces; needs `list` on `pods.metrics.k8s.io`). If the use is not known, the call throws and the findings of the Pod stay as they are: before the first read, for a Pod without measurement while the metrics API cannot be read, and for usage which is out of date (the metrics API could not be read, or did not list the Pod, for 3 intervals plus a minute; a Pod it does not list for an hour gets `null`). Without metrics-server it is always `null`.
- `ctx.certificates(data)` returns the certificates in a string: PEM (`CERTIFICATE` blocks; other blocks, private keys included, are skipped) or base64 of PEM or DER (a `caBundle`), as `{subject, issuer, notBefore, notAfter, isCA, dnsNames}`; `[]` if there is none.
- `ctx.credentials(secret)` returns the certificates and tokens konmon found in the data of a Secret (needs `uses: ["credentials"]`): `[{key, what, certificates, token}]`, `key` being the key of the data, `what` what it is ("certificate", "client certificate of user admin in the kubeconfig", "CA of cluster prod in the kubeconfig", "bearer token of Argo CD cluster prod", "token"), `certificates` as from `ctx.certificates`, and `token` a JWT with an expiry time: `{subject, issuer, issuedAt, notAfter}`. konmon finds PEM and DER certificates (also base64 of them) in any key, kubeconfigs (client certificates, tokens and CAs), the `config` of Argo CD cluster Secrets (`argocd.argoproj.io/secret-type: cluster`) and JWTs with `exp`; it does not check signatures. `konmon run` reads the Secrets every `--credentials-interval` (10m), `konmon check` once (with `-n` only in those namespaces; needs `list` on secrets); Helm release and service account token Secrets are not read. Only these fields are kept: the data never reaches a check, the database or a log. If they are not known, the call throws and the findings of the Secret stay as they are: before the first read, for a Secret which was not read while the Secrets cannot be read, when they were not read for 3 intervals plus a minute, and for a Secret which changed (e.g. was renewed) since it was read, until the next read. Secrets in namespaces konmon does not look into (`-n`, also with glob patterns, `--exclude-namespace`) are dropped before their data is looked at.
- `ctx.nodeDisk(node)` returns the disks of a Node from its kubelet's summary API (needs `uses: ["volume-stats"]`, read with the volume stats): `{time, root, image}`, `root` the kubelet's filesystem (nodefs) and `image` the one of the container images (imagefs; `null` if it is the same filesystem, or not reported; with a split image filesystem the container filesystem is one of the two), each with `usedBytes`, `capacityBytes`, `availableBytes`, `inodes`, `inodesUsed`, `inodesFree`. Used is capacity minus available, as the kubelet counts for eviction and image GC (for imagefs the kubelet's own `usedBytes` is only what the images take). No inode numbers on filesystems without them (btrfs). `null` if the kubelet reports none; throws if not known, like `ctx.volumeStats`.
- `ctx.volumeStats(pvc)` returns the usage of the volume of a PersistentVolumeClaim (`usedBytes`, `capacityBytes`, `availableBytes`, `inodes`, `inodesUsed`, `inodesFree`, and `node`, `pod`, `volume`, `time` of the measurement), or `null` if no Pod mounts it (needs `uses: ["volume-stats"]`). With `konmon run` it also has the growth: `growthBytesPerDay` (negative if it shrinks), `growthSince` and `fullAt` (when no byte is available any more at that growth), a least-squares line through the hourly samples of the last 3 days which konmon stores in the database every 10 minutes (`volume_usage`, pruned with `--retention`: shorter than 3 days shortens the line, shorter than a day means none); only after a day of samples, never with `konmon check`. `fullAt` is set only for steady growth: the line explains the samples (R² ≥ 0.9; not a one-off copy, not the sawtooth of log rotation) and the last day grew at least half as fast. A PVC recreated under the same name starts a new line. konmon reads it from the summary API of every kubelet via the API server proxy (`get` on `nodes/proxy`, `list` on `nodes`), every `--volume-stats-interval` (1m); virtual kubelets are skipped (`--volume-stats-node-selector`). If the usage is not known, the call throws and the findings of the PVC stay as they are: before the first read, for a PVC without stats while some kubelet cannot be asked (it may be mounted there), and for stats which are out of date (not read for 3 intervals). For a `local` PV on a shared filesystem (e.g. local-path) the kubelet reports the whole filesystem, not the claim; for a `hostPath` PV it reports nothing. `pvc-almost-full` therefore skips volumes of local-path and OpenEBS LocalPV hostpath (`pv.kubernetes.io/provisioned-by`; `sharedFilesystems=true` checks them): their fill level is the node's.
- `ctx.serverVersions()` returns the versions (`gitVersion`) of the API servers konmon talked to in the last 30 minutes, sorted (needs `uses: ["server-version"]`): two during an upgrade of a control plane with several API servers. It throws while none is known, which keeps the previous findings.
- `ctx.apiserverReadyz()` returns the readiness of the API server konmon is connected to, from `/readyz?verbose` (needs `uses: ["apiserver-readyz"]`): `{time, failed}`, `failed` its failing items as `{name, message}` (e.g. `{name: "etcd", message: "reason withheld"}`), none if it is ready. With several API servers it is the one konmon's connection goes to (a load balancer pins a connection). `konmon run` reads it every minute, `konmon check` once; every user may read it by default. If it is not known (before the first read, not read for 4 minutes, forbidden, or not answered by an API server), the call throws and the previous findings of the object stay.
- `ctx.nodeReboots(name)` returns when a Node rebooted, oldest first (needs `uses: ["node-boots"]`): `konmon run` records the boot ID (`status.nodeInfo.bootID`) of every Node in the database, and a new one is a reboot at the time konmon saw it. `[]` if none was seen, `null` if not known (`konmon check` without `--use-db`).
- Resource names are `resource.group` (`deployments.apps`); a name without a dot is the core group (`pods`).
- Secrets and the tokens of Rancher are metadata only: `tokens` and `samltokens` of `management.cattle.io` (plain text while the Rancher feature token-hashing is off) and `clusterregistrationtokens` (the token which registers a cluster). A check gets `apiVersion`, `kind` and `metadata`, without `data`, `stringData`, `type` (or `token`) and the annotations which hold a copy of the object: `kubectl.kubernetes.io/last-applied-configuration`, `objectset.rio.cattle.io/applied` (Fleet, Rancher) and `kapp.k14s.io/original`. konmon lists them with the metadata API, so the API server never sends `data`; these annotations do come with the metadata and are dropped before anything sees them. Other annotations are kept as they are. `"*"` does not include them: name `secrets` (or e.g. `tokens.management.cattle.io`) in `match` or `reads`. A database of an older konmon may hold full Rancher tokens: `konmon run` deletes them when it opens the database, and runs VACUUM and a checkpoint which truncates the WAL, so no copy stays in free pages. If a reader of the database blocks the checkpoint, konmon run exits with an error and tries again at the next start. Test cases get these types stripped the same way. A check which needs the certificates and tokens in Secrets uses `ctx.credentials` (below): konmon reads the data in Go and passes on only their expiry times.
- Objects are read-only views of konmon's cache (writes throw). Each property access returns a new view, so compare objects by `metadata.uid`, not with `===`. `ctx` is frozen and fresh for every call, but this is not isolation: module variables and globals are shared between calls, so don't keep state in them.
- `parseTime(s)` from `konmon` parses RFC3339 timestamps strictly; `new Date(s)` also accepts timestamps without a zone and reads them as local time.
- `Date` and `Math.random` are deterministic within an evaluation (`ctx.now`). There is no network or filesystem access, and the only import is `konmon`. A call which runs longer than `--check-timeout` fails.
- A check which throws keeps its previous findings for that object open, so `--for` does not start again, and opens one `check-error` finding per check ("failed for N objects, e.g. …").

A type in `reads` is kept in memory for the whole cluster: `configmap-key-missing` makes konmon watch all ConfigMaps (not stored in the database). Disable it on clusters with many large ConfigMaps. `secret-missing` likewise makes konmon watch the metadata of all Secrets; `secret-credential-expires-soon` and `helm-release-stuck` match them, so their metadata is also stored (never their data). Without `list` on secrets these checks are skipped.

Use your checks with `--checks DIR` (repeatable). `--disable-check NAME` (globs) turns checks off, `enabled: false` in the definition makes a check off by default so that only `--enable-check NAME` runs it, `--check-param check.param=value` changes parameters, and `konmon checks list` shows what is enabled (`--all` also the rest, with their state).

**Types:** `konmon checks types > konmon.d.ts` and a `tsconfig.json` like the one in [checks/](../checks/) give you completion and type errors in your editor.

**Tests:** put `NAME.test.yaml` next to a check. Each case has an object, optionally related objects, history, volume stats (`volumeStats`, for the object unless `namespace`/`pvc` are given; without it they are not collected yet, `[]` means not mounted; `stale` and `volumeStatsIncomplete` for the cases above), container usage (`containerUsage`, by container name, for the object; without it it is not collected yet, `{}` means not measured; `containerUsageTime`, `containerUsageStale`, `containerUsageIncomplete`), params and the time, and the expected findings (only the fields given are compared; `severity` is the effective one). `konmon checks test --checks DIR` runs them without a cluster. The core checks in [checks/](../checks/) are examples.

```yaml
check: pod-container-restarts
cases:
  - name: crash loop
    resource: pods
    object:
      metadata: {name: p, namespace: default}
      status:
        containerStatuses:
          - {name: app, restartCount: 7, ready: false, state: {waiting: {reason: CrashLoopBackOff}}}
    expect:
      - {container: app, message: "container app restarted 7 times, currently CrashLoopBackOff"}
```

