## konmon run

Watch the cluster, record history and send alerts

### Synopsis

Watch all resource types of the cluster and store every change in the
SQLite database. Every --eval-interval all checks run on all objects. A
warning or critical finding which is open for at least --for fires and is
sent to Alertmanager (if --alertmanager-url is given); info findings (best
practice) are stored, but never sent.

The kubeconfig is found like kubectl does (KUBECONFIG, ~/.kube/config), or
in-cluster config is used when running in a Pod.

```
konmon run [flags]
```

### Options

```
      --alert-log-bytes int                  Maximum size of the 'logs' annotation; longer logs are cut at the front. (default 4096)
      --alert-log-lines int                  Last log lines of the container in the 'logs' annotation of a firing alert about a Pod container (of the previous instance if it restarted). Needs get on pods/log. 0 disables it. (default 40)
      --alertmanager-url strings             Alertmanager base URL, e.g. http://alertmanager:9093. Can be given multiple times.
      --alertmanager-watchdog[=true|false]   Send an always-firing KonmonWatchdog alert, for a dead man's switch.
      --check-param stringArray              Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.
      --check-timeout duration               Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this. (default 1s)
      --checks stringArray                   Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --cluster-name string                  Value of the 'cluster' label of alerts. Empty: no label.
      --config stringArray                   Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.
      --context string                       Kubeconfig context to use. Default: current context.
      --crash-log-bytes int                  Maximum size of the stored logs of a failed container instance; longer logs are cut at the front. (default 16384)
      --crash-log-lines int                  Last log lines stored of a failed container instance (--store-crash-logs). (default 100)
      --crash-log-rate float                 Reads of crash logs per second at most; a crash-looping container is read at most every 10 minutes. (default 5)
      --credentials-interval duration        Time between two reads of the data of Secrets (needs list on secrets), for checks which use credentials (secret-credential-expires-soon, tls-host-mismatch). Only the expiry times, subjects and issuers (and DNS names) of the certificates and tokens in them are kept. 0 disables it and those checks. (default 10m0s)
      --disable-check strings                Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.
      --discovery-interval duration          Time between two discoveries of resource types (new CRDs). (default 5m0s)
      --enable-check strings                 Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.
      --eval-interval duration               Time between two evaluations of all objects. (default 30s)
      --exclude-namespace strings            Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings             Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --for duration                         How long a finding must be open before it fires. (default 2m0s)
  -h, --help[=true|false]                    help for run
      --history-window duration              How much condition history checks which use ctx.history can see. (default 24h0m0s)
      --ignore-finding-regex stringArray     Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --kubeconfig string                    Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --listen string                        Address for /healthz (liveness), /readyz (readiness, startup) and /metrics. Empty disables it. (default ":8080")
  -n, --namespace strings                    Namespaces to look into. Objects of other namespaces are not stored and not checked, so a check cannot read them either; cluster-scoped objects are always looked into. konmon still watches all namespaces: the permissions it needs do not change. Comma-separated, glob patterns allowed. Default: all namespaces.
      --no-revisions-for strings             Resource types (resource.group, globs allowed) to store without revisions.
      --resend-resolved duration             How long resolved alerts are re-sent to Alertmanager. (default 15m0s)
      --retention duration                   How long to keep history (revisions, condition changes, resolved findings, deleted objects, Node reboots). 0 keeps everything. (default 720h0m0s)
      --revisions[=true|false]               Store a compressed copy of every changed object, not only the latest version. (default true)
      --secrets-age-recipient stringArray    Store the data of Secrets, encrypted with age to this post-quantum public key (age1pq1..., from age-keygen -pq; repeatable): once per change, read when the watch sees a new version. konmon run cannot decrypt it; konmon web shows it with the identity. Not of Helm release and service account token Secrets. Needs get on secrets.
      --secrets-age-recipients-file string   Like --secrets-age-recipient: a file with one post-quantum public key (age1pq1...) per line.
      --store-crash-logs[=true|false]        Store the last log lines of container instances which failed (non-zero exit code, OOMKilled), read once when konmon sees them end: they outlive the next restart and the Pod. The web UI shows them on the Pod page. Logs can contain secrets: they are then in the database. Needs get on pods/log.
      --usage-interval duration              Time between two samples of container CPU and memory use from the metrics API (metrics-server), kept as hourly buckets for 'konmon suggest-requests', and the latest for checks which use container-usage (container-memory-near-limit). 0 disables it; then disable those checks too. (default 1m0s)
      --volume-stats-interval duration       Time between two reads of the volume usage from the kubelets (summary API via the API server, needs get on nodes/proxy), for checks which use volume-stats (pvc-almost-full). 0 disables it; then disable those checks too. (default 1m0s)
      --volume-stats-node-selector string    Label selector of the Nodes whose kubelets are asked for volume usage. The default skips virtual kubelets. (default "liqo.io/type!=virtual-node,type!=virtual-kubelet")
      --web-listen string                    Serve the web UI (like konmon web) on this loopback address, e.g. 127.0.0.1:8090: in a Pod reachable with kubectl port-forward only. Empty disables it.
      --web-logs[=true|false]                The web UI of --web-listen also shows the logs of Pods, read with the permissions of konmon (get on pods/log): whoever can port-forward to konmon can read the logs of all Pods.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

