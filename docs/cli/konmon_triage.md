## konmon triage

Walk through the findings and write ignore rules and condition polarity to a config file

### Synopsis

Walk through the open findings, grouped by pattern, and decide for each
group with one key: teach konmon the polarity of a condition (t, f, b; T, F, B
for all resource types), ignore findings like it (1-9: the scope, with the
number of findings it hides), snooze them (s), or keep them as a real problem
(k). Rules get a comment like "triage 2026-12-01: ignored": c replaces it
with your own, u undoes the last answer. The answers are written to the config
file (the last --config, or .konmon.yaml without it) after each decision,
keeping its comments. A missing file is created.
The cluster is never changed: review the file and deploy it like any config.

An ignore rule which hides only part of a group (only one object) leaves the
rest open, and triage asks about them next: 'konmon triage orphaned' walks the orphans one
by one, each with its own reason, like 'korphan ignore' (which wrote an
annotation into the cluster instead).

Findings come from listing the cluster once, like 'konmon check' (same flags),
or with --from-db from the database of a running 'konmon run' (--db).

With --baseline nothing is asked: every open finding gets a narrow ignore
rule (this object) which expires after --baseline-until, so the cluster is
quiet now and only new problems are reported. Running it again adds only new
findings. Failing checks and acknowledged findings are never baselined.

Examples:
  konmon triage --context prod
  konmon triage --context prod --config konmon.yaml
  konmon triage --config shared.yaml --config prod.yaml -n 'team-*'
  konmon triage --from-db --db /data/konmon.db --config konmon.yaml
  konmon triage orphaned --context prod --config konmon.yaml
  konmon triage --context prod --config konmon.yaml --baseline
  konmon triage --context prod --min-severity info   # also best practice

```
konmon triage [CHECK...] [flags]
```

### Options

```
      --baseline                           Do not ask: write one narrow ignore rule per open finding, so only new problems are reported. Like the baseline of a linter.
      --baseline-until string              Expiry of the --baseline rules: YYYY-MM-DD or a number of days (90d), so the findings come back for a real triage. Empty: never. (default "90d")
      --check-param stringArray            Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. Can be given multiple times.
      --check-timeout duration             Time limit for one call of a check function. (default 1s)
      --checks stringArray                 Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --config stringArray                 Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged. Default: .konmon.yaml in the current directory, created if missing.
      --context string                     Kubeconfig context to use. Default: current context.
      --disable-check strings              Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.
      --enable-check strings               Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.
      --exclude-namespace strings          Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings           Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --from-db                            Take the open findings from the database of 'konmon run' (--db) instead of listing the cluster.
      --group                              Show findings which a check groups (e.g. the objects of one Helm release) as one line; --group=false shows each. JSON output is never grouped. (default true)
  -h, --help                               help for triage
      --history-window duration            How much condition history checks can see. (default 24h0m0s)
      --ignore-finding-regex stringArray   Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --ignore-older-than string           Hide findings whose problem started before this: a duration (24h: unchanged for a day) or an RFC3339 timestamp. Combine with --ignore-younger-than for a time window.
      --ignore-younger-than string         Hide findings whose problem started more recently than this: a duration (5m: started in the last 5 minutes) or an RFC3339 timestamp. Findings without a start time (e.g. a missing resource request) are always shown.
      --kubeconfig string                  Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --min-severity string                Only show findings of this severity or higher: critical, warning or info (best practice, never alerts). Findings of a check named as an argument and failing checks are always shown. (default "warning")
  -n, --namespace strings                  Only show findings of objects in these namespaces (cluster-scoped objects are left out; failing checks are always shown). Comma-separated, glob patterns allowed. A type which may not be listed in all namespaces (RBAC) is listed in each of them, if there is no glob pattern.
      --snooze-for string                  How long s snoozes: a number of days (7d) or YYYY-MM-DD. (default "7d")
      --use-db                             Read condition history and the reboots of Nodes for checks from --db.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

