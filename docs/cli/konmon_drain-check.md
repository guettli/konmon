## konmon drain-check

Tell whether draining a Node is safe: PodDisruptionBudgets and room for its Pods elsewhere

### Synopsis

List the cluster once and tell whether draining the Node (or losing it)
interrupts the workload. It runs two checks for the Node:

  pdb-blocks-drain     PodDisruptionBudgets which make 'kubectl drain' hang
  node-loss-capacity   Pods which fit on no other Node: requests, taints,
                       node affinity, local or zonal volumes, Pod
                       (anti-)affinity and topology spread

It is the same as
  konmon check pdb-blocks-drain node-loss-capacity \
    --check-param pdb-blocks-drain.node=NODE --check-param node-loss-capacity.node=NODE
with a verdict at the end. node-loss-capacity also runs in 'konmon check' and
'konmon run' for every Node: whether the cluster survives the loss of any one.
Nothing is changed in the cluster.

Exit codes: 0 the drain is safe; 1 it is not (findings); 2 not everything
could be listed; 3 konmon could not check.

Examples:
  konmon drain-check worker-3
  konmon drain-check worker-3 --context prod -o json

```
konmon drain-check NODE [flags]
```

### Options

```
      --check-param stringArray            Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.
      --check-timeout duration             Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this. (default 1s)
      --checks stringArray                 Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --config stringArray                 Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.
      --context string                     Kubeconfig context to use. Default: current context.
      --disable-check strings              Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.
      --enable-check strings               Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.
      --exclude-namespace strings          Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings           Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --group[=true|false]                 Show findings which a check groups (e.g. the objects of one Helm release) as one line; --group=false shows each. -o wide and -o json are never grouped. (default true)
  -h, --help[=true|false]                  help for drain-check
      --history-window duration            How much condition history checks can see. (default 24h0m0s)
      --ignore-finding-regex stringArray   Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --ignore-older-than string           Hide findings whose problem started before this: a duration (24h: unchanged for a day) or an RFC3339 timestamp. Combine with --ignore-younger-than for a time window.
      --ignore-younger-than string         Hide findings whose problem started more recently than this: a duration (5m: started in the last 5 minutes) or an RFC3339 timestamp. Findings without a start time (e.g. a missing resource request) are always shown.
      --kubeconfig string                  Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
  -o, --output string                      Output format: text, wide (text with resource.group, as in ignore rules) or json. (default "text")
      --use-db[=true|false]                Read condition history, the reboots of Nodes and the usage history for checks from --db.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

