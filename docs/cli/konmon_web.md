## konmon web

Browse the findings and objects of the database in a web browser

### Synopsis

Serve a web UI for the database of 'konmon run' on localhost: the open and
recently resolved findings, the stored objects of all types with their
revisions (as diffs), condition history and findings. Tables can be
sorted, filtered and searched. It only reads the database (also while
'konmon run' writes it) and does not talk to the cluster.

With --logs, the page of a Pod also shows the last lines of the logs of
its containers: konmon does not store logs, it reads them from the
cluster of the kubeconfig (--kubeconfig, --context), with your
permissions. The Pod there must be the stored one (same UID): a
database of another cluster shows no logs.

It listens on 127.0.0.1 and answers only requests to localhost, so other
web sites cannot read it (DNS rebinding). Listening on another address
serves the UI to the network without authentication; do that only behind
a proxy which authenticates.

Examples:
  konmon web                       # http://127.0.0.1:8090
  konmon web --db /data/konmon.db --listen 127.0.0.1:9000
  konmon web --config ignore.yaml  # mark the findings ignore rules match
  konmon web --logs --context prod # also show the logs of Pods
  konmon web --secrets-age-identity konmon-secrets.key  # show the data of Secrets

With --secrets-age-identity (only with a loopback --listen), the page of
a Secret shows its data as konmon run stored it, encrypted
(--secrets-age-recipient): the keys of each stored version and how they
changed; a value is shown on a click. A file encrypted with a passphrase
(age -p) asks for it. Give the flag once per file, e.g. the old and the
new key after a change of the recipient.

```
konmon web [flags]
```

### Options

```
      --config stringArray                 Config file with ignore rules: the findings they match are marked ignored and hidden by default. Can be given multiple times.
      --context string                     Kubeconfig context to use. Default: current context.
  -h, --help                               help for web
      --kubeconfig string                  Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --listen string                      Address to listen on. A non-loopback address serves the UI to the network without authentication. (default "127.0.0.1:8090")
      --logs                               Show the logs of Pods, read from the cluster of the kubeconfig. Only with a loopback --listen.
      --secrets-age-identity stringArray   File with age identities (private keys, plain or encrypted with a passphrase) to show the data of Secrets stored by konmon run --secrets-age-recipient. Can be given multiple times. Only with a loopback --listen.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

