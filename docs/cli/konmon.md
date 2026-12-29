## konmon

Kubernetes Condition Monitor

### Synopsis

konmon checks the resources of a Kubernetes cluster: status.conditions
(the rules of check-conditions) and more checks, written in TypeScript or
JavaScript, and your own ones.

Ad hoc:      konmon check --context prod
Monitoring:  konmon run, which keeps a local copy with history in SQLite
             and sends alerts to Alertmanager; query it with 'konmon
             findings' and 'konmon history'.
False positives: 'konmon triage' fixes them in your config file, and
'konmon report' tells the maintainers.

### Options

```
      --db string           Path of the SQLite database. (default "konmon.db")
  -h, --help[=true|false]   help for konmon
      --log-level string    Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon certs](konmon_certs.md)	 - List the certificates and tokens of the cluster, the soonest expiring first
* [konmon check](konmon_check.md)	 - Run all checks once and print the findings
* [konmon checks](konmon_checks.md)	 - List, test and write checks
* [konmon drain-check](konmon_drain-check.md)	 - Tell whether draining a Node is safe: PodDisruptionBudgets and room for its Pods elsewhere
* [konmon findings](konmon_findings.md)	 - Show the findings which are open now, or were open at a given time
* [konmon history](konmon_history.md)	 - Show the condition changes and findings of one object over time
* [konmon orphaned](konmon_orphaned.md)	 - List resources which neither a controller nor a GitOps tool manages (created by hand, not in git)
* [konmon report](konmon_report.md)	 - Tell the maintainers about a false positive, an idea or a bug
* [konmon run](konmon_run.md)	 - Watch the cluster, record history and send alerts
* [konmon secrets-keygen](konmon_secrets-keygen.md)	 - Create a post-quantum age key pair for --secrets-age-recipient
* [konmon suggest-requests](konmon_suggest-requests.md)	 - Suggest CPU and memory requests from the observed usage
* [konmon triage](konmon_triage.md)	 - Walk through the findings and write ignore rules and condition polarity to a config file
* [konmon version](konmon_version.md)	 - Print the version
* [konmon volumes](konmon_volumes.md)	 - Show how full the volumes of PersistentVolumeClaims are, the fullest first
* [konmon web](konmon_web.md)	 - Browse the findings and objects of the database in a web browser

