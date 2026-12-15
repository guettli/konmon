## konmon web

Browse the findings and objects of the database in a web browser

### Synopsis

Serve a web UI for the database of 'konmon run' on localhost: the open and
recently resolved findings, the stored objects of all types with their
revisions (as diffs), condition history and findings. Tables can be
sorted, filtered and searched. It only reads the database (also while
'konmon run' writes it) and never talks to the cluster.

It listens on 127.0.0.1 and answers only requests to localhost, so other
web sites cannot read it (DNS rebinding). Listening on another address
serves the UI to the network without authentication; do that only behind
a proxy which authenticates.

Examples:
  konmon web                       # http://127.0.0.1:8090
  konmon web --db /data/konmon.db --listen 127.0.0.1:9000
  konmon web --config ignore.yaml  # mark the findings ignore rules match

```
konmon web [flags]
```

### Options

```
      --config stringArray   Config file with ignore rules: the findings they match are marked ignored and hidden by default. Can be given multiple times.
  -h, --help                 help for web
      --listen string        Address to listen on. A non-loopback address serves the UI to the network without authentication. (default "127.0.0.1:8090")
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

