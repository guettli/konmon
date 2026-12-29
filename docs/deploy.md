# Running konmon in a cluster

[deploy/](../deploy/) has everything konmon needs, in the namespace `konmon`:

To try it: `kubectl apply -k 'github.com/guettli/konmon/deploy?ref=main'`.

- a ServiceAccount with `get`, `list` and `watch` on everything (a ClusterRole; `get` on `pods/log` is for the [`logs` annotation](#alerts) of alerts). Checks see only the metadata of Secrets and of the tokens of Rancher (`tokens`, `samltokens` and `clusterregistrationtokens` of `management.cattle.io`; the watch uses the metadata API). For [`secret-credential-expires-soon` and `tls-host-mismatch`](checks.md) konmon also lists Secrets with their data every `--credentials-interval` (10m; not Helm releases and service account tokens), in pages of 100, and keeps only the expiry times, subjects, issuers and DNS names of the certificates and tokens in them; the data never reaches a check, the database or a log. If konmon should not read Secret data, run with `--credentials-interval=0` (that disables both checks), or without `list` on secrets. RBAC cannot exclude Secrets from `*`; if that is too much, list the resources explicitly: konmon skips types it may not list and logs them once (`list` on `pods.metrics.k8s.io` is for [`suggest-requests`](usage.md#suggesting-resource-requests) and `container-memory-near-limit`; `list` on `nodes` and `get` on `nodes/proxy` are for the volume usage of [`pvc-almost-full`](checks.md), read from the kubelet summary API. `nodes/proxy` reaches the whole kubelet API, which is powerful: if you do not want to grant it, disable the check with `--disable-check pvc-almost-full --volume-stats-interval=0`);
- a PersistentVolumeClaim for the database (`/data`, 2Gi) of the default StorageClass: without a default StorageClass, set `storageClassName`, or the Pod stays Pending;
- a ConfigMap `konmon-config` with the [config file](config.md) (`/config/konmon.yaml`). konmon reads it at startup: restart it after a change, or let [Reloader](https://github.com/stakater/Reloader) do it (`reloader.stakater.com/auto: "true"` on the Deployment);
- a Deployment with exactly one replica (one writer per database), non-root, read-only root filesystem, and these probes:
  - startup and readiness on `/readyz`: OK only once konmon has evaluated, and while evaluations run. So a rollout is complete only when the new konmon really monitors, and a release which never evaluates leaves the Deployment unavailable (and fails a Flux or Argo CD health check) instead of looking healthy. The startup probe allows 10 minutes for discovery, the initial list of all resource types and the first evaluation, which runs as soon as the list is complete (`failureThreshold: 60`, `periodSeconds: 10`); raise it for a very big cluster.
  - liveness on `/healthz`: fails when evaluations stop, so a restart lists everything again. Without a startup probe it is OK for the first 10 minutes before the first evaluation.

For real use, pin a [release](https://github.com/guettli/konmon/releases) (the manifests and the image) and set the cluster name and Alertmanager in your own `kustomization.yaml`:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - github.com/guettli/konmon/deploy?ref=vX.Y.Z # a release which contains deploy/
images:
  - name: ghcr.io/guettli/konmon
    newTag: vX.Y.Z
patches:
  - target:
      kind: Deployment
      name: konmon
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --cluster-name=prod
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --alertmanager-url=http://alertmanager.monitoring.svc:9093
configMapGenerator:
  - name: konmon-config
    namespace: konmon
    behavior: replace
    files:
      - konmon.yaml # written with konmon triage
```

CI deploys these manifests on a kind cluster for every change ([hack/e2e.sh](../hack/e2e.sh)).

To look at the history, run the commands inside the Pod (the image is distroless, `/konmon` is the only binary):

```console
kubectl -n konmon exec deploy/konmon -- /konmon findings --db /data/konmon.db --at 3h
kubectl -n konmon exec deploy/konmon -- /konmon history --db /data/konmon.db -n kube-system pods/coredns-6799fbcd5-abcde
```

Triage on your machine, with the config you deployed, and put the result back into the ConfigMap: `konmon triage --context prod --config konmon.yaml`.

## Important flags of `konmon run`

| Flag | Default | |
|---|---|---|
| `--db` | `konmon.db` | SQLite database |
| `--context` | current | kubeconfig context; in a Pod the in-cluster config is used |
| `--for` | `2m` | how long a finding must be open before it fires |
| `--eval-interval` | `30s` | time between two evaluations |
| `--retention` | `720h` | history to keep (revisions, condition changes, resolved findings, deleted objects, usage buckets); `0` keeps everything |
| `--usage-interval` | `1m` | sampling of container CPU/memory from the metrics API for [`suggest-requests`](usage.md#suggesting-resource-requests) and `container-memory-near-limit`; `0` disables it (then also `--disable-check container-memory-near-limit`, or konmon does not start) |
| `--revisions` / `--no-revisions-for` | `true` / none | keep a gzip copy of every change, per resource type |
| `-n`, `--namespace` | all namespaces | the namespaces to look into; globs, everything outside is not stored and not checked |
| `--exclude-namespace` | none | globs, not stored and not checked |
| `--exclude-resource` | leases, endpointslices, events.k8s.io | `resource.group` globs; not checked or stored, but checks may read them |
| `--checks` | none | directory with own checks, repeatable |
| `--disable-check` | none | check names, globs; wins over `--enable-check` |
| `--enable-check` | none | check names, globs; for the checks which are off by default (see [checks](checks.md)) |
| `--check-param` | none | `check.param=value`, repeatable; the check may be a glob (`*-expires-soon.warningDays=21`) |
| `--config` | none | config file with ignore rules (below), repeatable |
| `--ignore-finding-regex` | none | drop findings; matched against `check resource namespace/name message`. Prefer `--config` |
| `--alertmanager-url` | none | repeatable; without it konmon only records |
| `--alertmanager-watchdog` | `false` | always-firing `KonmonWatchdog` alert for a dead man's switch |
| `--cluster-name` | none | `cluster` label on all alerts |
| `--alert-log-lines` / `--alert-log-bytes` | `40` / `4096` | the [`logs` annotation](#alerts) of alerts about a container; `0` lines disables it |
| `--store-crash-logs` | `false` | store the last lines (`--crash-log-lines` 100, `--crash-log-bytes` 16384) of container instances which failed, see [crash logs](#crash-logs) |
| `--secrets-age-recipient` | | store the data of Secrets encrypted with age to this public key (repeatable; `--secrets-age-recipients-file`), see [Secrets, encrypted](#secrets-encrypted) |
| `--listen` | `:8080` | `/healthz` (liveness), `/readyz` (startup, readiness), [`/metrics`](#monitoring-konmon) |

Parameters of the checks: see [Checks](checks.md#core-checks).

## Alerts

| Label | Value |
|---|---|
| `alertname` | `KonmonFinding` |
| `check` | the check name, e.g. `conditions`; `check-error` if a check failed |
| `severity` | from the check |
| `cluster` | `--cluster-name` |
| `group`, `resource`, `namespace`, `name` | the object |
| `condition` | condition type(s), e.g. `Ready` or `Failed/FailureTarget` |
| `container` | e.g. for `pod-container-restarts` |
| `key` | the finding key, if there is no condition or container |

Annotations: `summary` (the output line), `since`, the finding's `details` (for `conditions`: `status`, `reason`, `message`), `description` (what the check reports, from its [doc](checks.md#docs); also for your own checks with a doc) and, for the core checks, `runbook_url`: the [page of the check](checks/csr-pending.md) with why it matters and how to fix it, for the version of konmon (`main` for a build which is not a release). A detail named `description` or `runbook_url` wins. A `check-error` alert gets the `runbook_url` of the check which failed. `konmon checks explain CHECK` shows the same in the terminal.

A firing alert about a Pod also gets the annotation `logs`: the last `--alert-log-lines` (40) log lines of the container, at most `--alert-log-bytes` (4096) bytes, cut at the front (the first line is then `[... truncated by konmon ...]`). The logs are of the previous instance if the container restarted (that is the one which crashed), else of the current one. The first line says which:

Which container: the one the finding names (e.g. `pod-container-restarts`). A finding about the whole Pod (e.g. `conditions` on a failed Job Pod) gets the logs of the first container whose current or previous instance exited non-zero (init containers first); if none did and the Pod has exactly one container, of that one; otherwise no `logs`.

```
konmon: last 40 lines of container postgres, previous instance (restartCount 1389)
FATAL:  could not open file "base/16384/2601": No such file or directory
```

A container which never ran (`ImagePullBackOff`) has no logs and gets no `logs` annotation. The logs are fetched only for alerts which are sent, once per container instance (Pod UID, container, restart count): re-sending the alert on every evaluation does not fetch them again. konmon needs `get` on `pods/log` (the ClusterRole of deploy/ has it). If the fetch fails, the alert is sent anyway, with `konmon: could not fetch logs: <error>` as `logs`; konmon logs the error, and tries again after 5 minutes or after the next restart. Resolved alerts have no `logs`.

## Crash logs

The kubelet keeps the logs of only the previous instance of a container, and none once the Pod is deleted: after
the next crash, a rollout or the cleanup of a Job, "why did it crash at 03:00?" has no answer. With
`--store-crash-logs` konmon reads the last lines (with timestamps) of every container instance which ended with a
non-zero exit code or OOMKilled, once, when it sees it end in the watch of Pods, and stores them in the database
(kept for `--retention`; older crashes are not read). The Pod page of the web UI shows them, also for deleted
Pods. Reads are rate limited (`--crash-log-rate`, 5 per second); a crash-looping container is read at most every
10 minutes (its newest crash then, also when it runs stably since), and in a burst of crashes beyond what waits in
the queue the newest crash per container waits for its turn. An instance is read only once, also across restarts
of konmon; a read which fails for a passing reason (the API server or kubelet) is tried again, up to 3 times a
minute apart. If the logs could not be read (the Pod was deleted first, the container restarted again, no
permission), the row says why. konmon needs `get` on `pods` and `pods/log` (the ClusterRole of deploy/ has them);
with the flag Pods are watched even if no check reads them.

Logs often contain tokens or personal data: with this flag they are in the database and its backups. It is off
by default. The web UI of `konmon run --web-listen` shows them only with `--web-logs`; `konmon web` only on a
loopback `--listen`.

## Secrets, encrypted

By default konmon stores only the metadata of Secrets, without the annotations which hold a copy of the data
(`kubectl.kubernetes.io/last-applied-configuration` and the like): the database and its backups hold no
credentials of Secrets. With
`--secrets-age-recipient age1pq1...` (repeatable, or `--secrets-age-recipients-file` with one per line) konmon also
stores their data, encrypted with [age](https://age-encryption.org) to these public keys, so that "which key of
which Secret changed at 03:00?" has an answer later:

```sh
konmon secrets-keygen -o konmon-secrets.key  # on your laptop; prints the public key: age1pq1...
# (or: age-keygen -pq -o konmon-secrets.key; age-keygen -y konmon-secrets.key, age 1.3 or newer)
konmon run --secrets-age-recipient age1pq1...
```

- The watch stays metadata-only (with the flag the metadata of all Secrets is stored, also if no check needs it).
  When it sees a new version of a Secret, konmon reads that Secret once (`get` on `secrets`; the ClusterRole of
  deploy/ has it), encrypts its type and data, stores the ciphertext and keeps no reference to the plaintext (until
  Go's garbage collector reuses the memory it is in the process's heap, like every response konmon reads). A version
  whose data did not change (only labels or annotations) is not stored again. Reads are rate limited (20 per second):
  at each start konmon reads every Secret once, 10000 Secrets take about 8 minutes (and are 10000 entries in the API
  server's audit log). A read or write which fails is tried again 30 s, 1 and 1.5 minutes later, then that version is
  given up (`konmon_secret_reads_failed_total`; the next change, or the next start, stores it). Where konmon may not
  read the Secrets of a namespace it logs a warning, stores none of them and tries again every 10 minutes
  (`konmon_secret_data_forbidden_namespaces`); if it may not even list Secrets:
  `konmon_skipped_resource_type{resource="secrets"}`.
- Not read: Helm release Secrets (`sh.helm.release.v1.*`, large, and their values often hold the secrets of other
  Secrets) and service account token Secrets (tokens which do not expire).
- Change detection without being able to decrypt: konmon keeps, in memory only, an HMAC of each Secret's data with
  a random key of the running process; never a plain hash (it would allow guessing weak passwords). After a restart
  each Secret is read once more; a version stored already is not stored again.
- Only post-quantum keys (`konmon secrets-keygen`, or `age-keygen -pq` of age 1.3 or newer): the data is kept for long, and ciphertext recorded
  today could be decrypted by a quantum computer later if it were encrypted to a classic X25519 key.
- Each row is padded (to a power of two, at least 512 bytes), so its size tells little about the data. The row's
  Secret (UID) and version are encrypted with the data and checked on decryption, so a row copied to another
  Secret is detected.
- Kept for `--retention`; the newest version of a Secret which still exists is kept longer: it is the data now.

What it protects against and what not: a copy of the database (the volume, a backup, a copy on a laptop) holds only
ciphertext. konmon run has only the public keys: neither it nor its web UI (`--web-listen`) can decrypt. Whoever has
the identity (the private key) can read every stored version, including old values which were rotated away: keep it
off the cluster and protect it (`age-keygen` output can itself be encrypted with a passphrase: `age -p`). Whoever
can write the database can add or replace rows (the recipients are public): the history proves nothing against
such an attacker. The ClusterRole of deploy/ allows konmon to read all Secrets anyway (without the flag it chooses to
read only their metadata); with the flag it reads their data.

To see the data, start `konmon web` on your laptop with the identity, on a copy of the database:

```sh
konmon web --db konmon.db --secrets-age-identity konmon-secrets.key
```

The page of a Secret then shows under "Data" each stored version (newest first) with its keys, their sizes and what
changed against the version before (keys added, changed, removed); a click on "show" decrypts and shows one value
(binary ones as base64). Without a click it shows what can be read from a value without showing it: the
certificates in it (subject, issuer, DNS names, expiry; expired and expiring within 30 days marked; of a bundle the first 5 and the earliest expiry of the others), the type of a PEM
private key, and the registries of a docker config (`.dockerconfigjson`, `.dockercfg`; host names only, an entry with anything else in its name is left out). Versions stored again unchanged after a restart of konmon run are left out; a version
encrypted to another key says so (what changed in the version after it is then not known). The newest 100
versions are shown. `--secrets-age-identity` can be given several times (the old and the new key
after a change of the recipient); a file encrypted with a passphrase (`age -p`, armored or not) asks for it on the
terminal. It works only on a loopback `--listen`, and the identity stays in the `konmon web` process: the browser
gets the key names, and a value only on a click (`Cache-Control: no-store`). Without the flag the page shows only
when the data changed. The data is never in the search, the YAML or the CSV of an object.

## Monitoring konmon

A broken konmon cannot report that it is broken. `/metrics` (on `--listen`, Prometheus text format) lets something else do it:

| Metric | |
|---|---|
| `konmon_evaluations_total` | counter of successful evaluations |
| `konmon_last_evaluation_timestamp_seconds` | time of the last one; 0 before the first |
| `konmon_evaluation_interval_seconds` | `--eval-interval` |
| `konmon_start_time_seconds` | start of the process |
| `konmon_build_info{version}` | always 1 |
| `konmon_stale_resource_type_since_timestamp_seconds{resource}` | one series per watched type whose list and watch calls have failed for more than 2 minutes, or whose first list has not finished after 2 minutes; the value is the time of the first failed call (or of the start) |
| `konmon_skipped_resource_type{resource,reason}` | one series per type konmon does not watch because listing it failed at discovery (`Forbidden`, `NotFound`, `MethodNotAllowed`); tried again at every discovery |
| `konmon_secret_versions_stored_total`, `konmon_secret_reads_failed_total`, `konmon_secret_data_forbidden_namespaces` | with [`--secrets-age-recipient`](#secrets-encrypted): versions of the data of Secrets stored, versions given up, namespaces where konmon may not read Secrets |

Alert when konmon makes less than a third of the evaluations it should. The rate over 15 minutes also catches a konmon which evaluates once after each liveness restart and then stalls (about 0.1), which a check of the last timestamp misses. Sum per cluster: each pod is its own series, and after a rollout the old pod's series covers the start of the window. Expect it to fire about 20 minutes after konmon stopped evaluating normally (the old rate has to leave the window, then `for`). An evaluation which takes longer than the interval makes the next tick wait, so a konmon which needs 2 × `--eval-interval` per evaluation reads 0.5 and does not fire:

```yaml
- alert: KonmonNotEvaluating
  expr: >-
    sum by (cluster) (rate(konmon_evaluations_total[15m]))
    * on (cluster) max by (cluster) (konmon_evaluation_interval_seconds)
    < 0.3
  for: 10m
```

A type which konmon may no longer read (RBAC changed after the start, a broken conversion webhook) does not stop the evaluations: konmon keeps evaluating its objects as they were at the last successful call, so their findings do not change any more. konmon logs `cannot list or watch resource, its objects are stale` and keeps retrying. A type whose first list does not finish (a slow list on a big cluster, a stream which never ends) counts as stale too. Alert on it:

```yaml
- alert: KonmonStaleResourceType
  expr: konmon_stale_resource_type_since_timestamp_seconds
  for: 15m
```

A type which konmon may not list at its start is skipped, not stale: after a restart (a new release), a type which became forbidden shows up as `konmon_skipped_resource_type{reason="Forbidden"}`. If konmon may read everything (the ClusterRole of deploy/), alert on that too:

```yaml
- alert: KonmonSkippedResourceType
  expr: konmon_skipped_resource_type{reason="Forbidden"}
  for: 15m
```

A kubelet whose summary API konmon cannot read (or Nodes it cannot list, `node=""`) means the volumes there are not checked by `pvc-almost-full`; their findings keep their state. Alert on it:

```yaml
- alert: KonmonVolumeStatsFailing
  expr: konmon_volume_stats_failed_node
  for: 15m
```

If the metrics API (metrics-server) cannot be read, `container-memory-near-limit` checks nothing; its findings keep their state. A cluster which does not serve the metrics API at all (no metrics-server) is not a failure: konmon logs it, and the check finds nothing.

```yaml
- alert: KonmonContainerUsageFailing
  expr: konmon_container_usage_failed == 1
  for: 15m
```

Also alert when konmon is not scraped at all: not running, crash-looping before it serves, or not found by the scraper, for example `absent(up{job="konmon"}) or up{job="konmon"} == 0`. deploy/ has no Service or scrape annotation; point your scraper at the Pod's `http` port (8080), path `/metrics`.

## Web UI

`konmon run --web-listen=127.0.0.1:8090` serves the web UI of `konmon web` (see [usage](usage.md)) from the
running monitor, on the live database. It listens on a loopback address only (konmon refuses others: the UI has
no authentication), so in a Pod it is reachable with port-forward:

```sh
kubectl -n konmon port-forward deploy/konmon 8090:8090
# open http://localhost:8090
```

Before you enable it:

- **Who can see it:** anyone allowed `pods/portforward` in the namespace of konmon reads what konmon stores
  of the whole cluster (all watched objects, their history, events; the data of Secrets is never stored).
  That can be more than their own RBAC allows. Containers in the same Pod (sidecars) share loopback and
  reach it too.
- **Logs:** `--web-logs` lets the UI show the last lines of the logs of Pods, read with the permissions of
  konmon (`get` on `pods/log`): then whoever can port-forward to konmon reads the logs of every Pod, and logs
  often contain tokens or personal data. It is off by default.
- **Memory:** the UI runs in the process of the monitor, within its memory limit. It serves two API requests
  at a time (more wait) and uses its own read-only database handle with two connections; pages like Pods,
  Nodes and Images decode all stored Pods. On big clusters raise the memory limit.

Without `--web-listen`, the image (distroless: no shell, no tar) offers no way to copy the database out with
kubectl; use `kubectl exec ... /konmon findings|history` as above, or enable `--web-listen`.

## Memory and disk

The informers keep all watched objects in memory, without `managedFields`. A first test on a small cluster (1,264 objects, 138 types) produced a 10 MB database, of which 2 MB were compressed revisions. Most of the size is the latest version of every object. Revisions grow with the change rate of the cluster. Use `--no-revisions-for` for types that change often but whose history you don't need.

