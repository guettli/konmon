## konmon check

Run all checks once and print the findings

### Synopsis

List all objects of the cluster once, run the checks and print the
findings, like check-conditions does. Nothing is stored. Severities are
like log levels: crit (critical) and warn (warning) alert in 'konmon run',
info (best practice) never alerts and is hidden unless --min-severity info.
Each line starts with its level: INFO, GUESS (a condition of a type konmon
does not know whether True or False is healthy for: shown, never alerts,
not counted for exit code 1 unless the check is named; 'konmon triage'
teaches it), UNKNOWN (a condition whose status is Unknown), WARN, CRIT,
in that order, so the most severe come last.

With CHECK arguments (names, glob patterns allowed) only these checks run,
and only the resource types they need are listed. A check which is off by
default runs if an argument is its name ('konmon checks list --all' shows
them); a glob pattern does not turn it on.

Exit codes: 0 no such findings as for 1; 1 warning or critical findings,
or any finding of a check named as an argument (of the findings shown:
with --min-severity crit, warnings do not count); 2 no such findings, but some
resource types or API groups could not be listed (other than forbidden
ones, which are printed); 3 konmon could not check (invalid flags, cluster
not reachable, --timeout); 4 with --fail-on-unused-rules, no reason for
1 or 2, but rules to clean up. A glob pattern does not name a check: 'konmon
check orphaned' exits 1 on orphans (a CI gate), 'konmon check' and
'konmon check "*"' do not. When the output goes to a file or a pipe,
a line on stderr says why the exit code is 1, 2 or 4.

--unused-rules lists the ignore and acknowledged rules of the config files
which match no finding of this run: the problem may be gone, or it comes
back from time to time; check, then delete them. And the rules which
expired, or expire within --expiring-within: renew them ('konmon triage'
asks again about their findings) or let them go. A rule only for checks
which got no data (without --use-db, metrics-server, the kubelets, Secrets)
is listed as not known, and does not count for exit 4. Run it with the
--config and the flags of the deployed 'konmon run'.

--repeat runs the check again and again, --while until no warning or
critical finding matches a regular expression: 'konmon check --while StillProvisioning;
music' plays music once the condition is gone. In both, network errors
are printed and retried.

Checks which use condition history need --use-db: the history is read from
the database of a running 'konmon run' (--db).

Examples:
  konmon check --context prod
  konmon check -n my-app --min-severity info   # also best practice
  konmon check conditions 'pod-*'
  konmon check orphaned -n my-app   # exit code 1 if there are orphans (= konmon orphaned)
  konmon check -o json | jq '.findings[] | select(.severity == "critical")'
  konmon check -o wide   # resource.group, as in ignore rules
  konmon check --while . --timeout 10m   # wait until healthy
  konmon check --repeat --ignore-younger-than 5m
  konmon check --config konmon.yaml --fail-on-unused-rules   # CI: a rule which hides nothing

```
konmon check [CHECK...] [flags]
```

### Options

```
      --check-param stringArray             Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.
      --check-timeout duration              Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this. (default 1s)
      --checks stringArray                  Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --config stringArray                  Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.
      --context string                      Kubeconfig context to use. Default: current context.
      --disable-check strings               Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.
      --enable-check strings                Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.
      --exclude-namespace strings           Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings            Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --expiring-within string              With --unused-rules: list the rules which expire within this time, as days (14d) or a duration (12h). 0d: none. (default "14d")
      --fail-on-unused-rules[=true|false]   Like --unused-rules, and exit 4 if it lists a rule (not one whose checks got no data), unless there is a reason for exit 1 or 2. For CI. With the default --expiring-within, a gate fails 14 days before a rule expires; --expiring-within 0d does not.
      --group[=true|false]                  Show findings which a check groups (e.g. the objects of one Helm release) as one line; --group=false shows each. -o wide and -o json are never grouped. (default true)
  -h, --help[=true|false]                   help for check
      --history-window duration             How much condition history checks can see. (default 24h0m0s)
      --ignore-finding-regex stringArray    Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --ignore-older-than string            Hide findings whose problem started before this: a duration (24h: unchanged for a day) or an RFC3339 timestamp. Combine with --ignore-younger-than for a time window.
      --ignore-younger-than string          Hide findings whose problem started more recently than this: a duration (5m: started in the last 5 minutes) or an RFC3339 timestamp. Findings without a start time (e.g. a missing resource request) are always shown.
      --interval duration                   With --while or --repeat: pause between two runs. (default 15s)
      --kubeconfig string                   Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --min-severity string                 Only show findings of this severity or higher: crit (critical), warn (warning) or info (best practice, never alerts). Findings of a check named as an argument and failing checks are always shown. (default "warning")
      --name string                         Text for the summary line, to tell several terminals apart.
  -n, --namespace strings                   Only show findings of objects in these namespaces (cluster-scoped objects are left out; failing checks are always shown). Comma-separated, glob patterns allowed. A type which may not be listed in all namespaces (RBAC) is listed in each of them, if there is no glob pattern.
  -o, --output string                       Output format: text, wide (text with resource.group, as in ignore rules) or json. (default "text")
      --repeat[=true|false]                 Repeat forever (until Ctrl-C).
      --retry-count int                     Network errors before the first successful run: retry this often, a second apart. Later runs of --repeat and --while retry forever. 0: retry forever. (default 5)
      --timeout duration                    Give up after this time, exit code 3. 0: no limit.
      --unused-rules[=true|false]           After the findings, list the rules of --config and --ignore-finding-regex which match no finding of this run (the problem may be gone), which expired, or which expire within --expiring-within: delete or renew them. Give the flags of the deployed konmon (--config, --exclude-namespace, --disable-check, ...): a rule for a namespace or check this run leaves out looks unused. Not with --namespace, check names, --repeat or --while.
      --use-db[=true|false]                 Read condition history, the reboots of Nodes and the usage history for checks from --db.
      --while string                        Repeat while a warning or critical finding matches this regular expression, then exit 0. It is matched against the line as shown (with -o wide: resource.group). Only matching findings are shown. '.' waits until there are no warning or critical findings.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

