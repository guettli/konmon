## konmon checks test

Run the *.test.yaml files of the core checks and of --checks directories

### Synopsis

Run the test cases next to the checks, without a cluster. Each
NAME.test.yaml holds cases for one check: an object, related objects, the
time and the expected findings. See the files in the checks directory of the
konmon repository. It also fails if a core check has no test file, or a
parameter which no case sets to a value other than its default.

```
konmon checks test [flags]
```

### Options

```
  -h, --help[=true|false]   help for test
```

### Options inherited from parent commands

```
      --check-param stringArray            Override a check parameter: check.param=value, e.g. pod-container-restarts.restarts=10. The check may be a glob pattern: it sets the param on every matching check which has it, e.g. '*-expires-soon.warningDays=21'. Can be given multiple times.
      --check-timeout duration             Limit of CPU time for one call of a check function (on Linux; elsewhere wall-clock time). Time spent waiting for a CPU does not count; the wall-clock limit is 10 times this. (default 1s)
      --checks stringArray                 Directory with own checks (*.ts, *.js). A check with the name of a core check replaces it. Can be given multiple times.
      --config stringArray                 Config file with ignore rules and condition polarity (YAML, see docs/config.md). Can be given multiple times: the rules are merged.
      --db string                          Path of the SQLite database. (default "konmon.db")
      --disable-check strings              Checks to disable, by name. Comma-separated, glob patterns allowed. Wins over --enable-check.
      --enable-check strings               Checks to enable which are off by default, by name. Comma-separated, glob patterns allowed. 'konmon checks list --all' shows them.
      --exclude-namespace strings          Namespaces to ignore (not stored, not checked). Comma-separated, glob patterns allowed.
      --exclude-resource strings           Resource types not to check or store, as resource.group (core: resource). Comma-separated, glob patterns allowed. A check can still read them if it lists them in reads. Of Secrets and the tokens of Rancher, only the metadata is read, and only for a check which names them. (default [leases.coordination.k8s.io,endpointslices.discovery.k8s.io,events.events.k8s.io])
      --ignore-finding-regex stringArray   Drop findings matching this regex (Go syntax). Matched against: 'check resource namespace/name message'. Can be given multiple times.
      --log-level string                   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon checks](konmon_checks.md)	 - List, test and write checks

