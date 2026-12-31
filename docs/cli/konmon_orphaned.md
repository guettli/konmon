## konmon orphaned

List resources which neither a controller nor a GitOps tool manages (created by hand, not in git)

### Synopsis

List the resources which neither a controller nor a GitOps tool manages:
created by hand (kubectl apply, a plain helm install, the Rancher UI) and
not in git. Like korphan.

A resource is managed, and not listed, if it has an ownerReference, carries
the marks of Flux, Argo CD or Fleet, was created by the control plane or the
distribution, belongs to a managed Helm release, or is reconciled by an
operator which sets no ownerReference. A Pod or Job without owner is only
listed once it is older than maxDebugPodAge (2h); a finished Job with
ttlSecondsAfterFinished never. 'konmon checks list --all'
and docs/checks.md describe the check and its params.

It is the same as 'konmon check orphaned', with the same flags. The check is
off by default, so 'konmon check' alone does not run it.

To keep a resource which is meant to be there: the annotation
korphan.guettli.github.io/ignore=<reason>, an ignore rule in the config file
('konmon triage orphaned' walks the orphans one by one), or
--check-param orphaned.skipKinds=GROUP/KIND.

Exit codes: 0 no orphans; 1 orphans (a CI gate); 2 no orphans, but some
resource types could not be listed; 3 konmon could not check.

Examples:
  konmon orphaned --context prod
  konmon orphaned -n my-app
  konmon orphaned --group=false   # each object, not one line per Helm release
  konmon orphaned -o json

```
konmon orphaned [flags]
```

### Options

```
      --check-param stringArray            Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.
      --check-timeout duration             Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this. (default 1s)
      --checks stringArray                 Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --config stringArray                 Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.
      --context string                     Kubeconfig context to use. Default: current context.
      --exclude-namespace strings          Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings           Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --group[=true|false]                 Show findings which a check groups (e.g. the objects of one Helm release) as one line; --group=false shows each. -o wide and -o json are never grouped. (default true)
  -h, --help[=true|false]                  help for orphaned
      --history-window duration            How much condition history checks can see. (default 24h0m0s)
      --ignore-finding-regex stringArray   Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --ignore-older-than string           Hide findings whose problem started before this: a duration (24h: unchanged for a day) or an RFC3339 timestamp. Combine with --ignore-younger-than for a time window.
      --ignore-younger-than string         Hide findings whose problem started more recently than this: a duration (5m: started in the last 5 minutes) or an RFC3339 timestamp. Findings without a start time (e.g. a missing resource request) are always shown.
      --interval duration                  With --while or --repeat: pause between two runs. (default 15s)
      --kubeconfig string                  Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --min-severity string                Only show findings of this severity or higher: crit (critical), warn (warning) or info (best practice, never alerts). Findings of a check named as an argument and failing checks are always shown. (default "warning")
      --name string                        Text for the summary line, to tell several terminals apart.
  -n, --namespace strings                  Only show findings of objects in these namespaces (cluster-scoped objects are left out; failing checks are always shown). Comma-separated, glob patterns allowed. A type which may not be listed in all namespaces (RBAC) is listed in each of them, if there is no glob pattern.
  -o, --output string                      Output format: text, wide (text with resource.group, as in ignore rules) or json. (default "text")
      --repeat[=true|false]                Repeat forever (until Ctrl-C).
      --retry-count int                    Network errors before the first successful run: retry this often, a second apart. Later runs of --repeat and --while retry forever. 0: retry forever. (default 5)
      --timeout duration                   Give up after this time, exit code 3. 0: no limit.
      --use-db[=true|false]                Read condition history, the reboots of Nodes and the usage history for checks from --db.
      --while string                       Repeat while a warning or critical finding matches this regular expression, then exit 0. It is matched against the line as shown (with -o wide: resource.group). Only matching findings are shown. '.' waits until there are no warning or critical findings.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

