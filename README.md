# konmon: Kubernetes Condition Monitor

Documentation: [guettli.github.io/konmon](https://guettli.github.io/konmon/)

What is wrong in your cluster right now? No install needed, only Go and a kubeconfig:

```sh
go run github.com/guettli/konmon@latest check
```

It lists all resources once (every CRD included), prints what is unhealthy, and exits with 1 if something is. It is the successor of [check-conditions](https://github.com/guettli/check-conditions): see [coming from check-conditions](docs/usage.md#coming-from-check-conditions).

konmon also watches **all** resources of a Kubernetes cluster (including every CRD), keeps a local copy with history in SQLite, runs **checks written in TypeScript or JavaScript** on every object, and sends alerts to Alertmanager.

The core checks (unhealthy `status.conditions` of any resource, crash-looping or unstartable containers, Services without endpoints, dangling references, full volumes, certificates and kubeconfig or Argo CD credentials which expire soon, and more; ported from [check-conditions](https://github.com/guettli/check-conditions), [k8sgpt](https://github.com/k8sgpt-ai/k8sgpt) and [Popeye](https://github.com/derailed/popeye)) are ordinary check files embedded in the binary. Your own checks work exactly the same way: no recompiling, and a check of yours with the name of a core check replaces it.

Conditions have one big advantage over logs and events: they show the current state, and a warning disappears as soon as the desired state is reached. But `status.conditions` only shows *now*. konmon records every change, so you can answer "what was wrong at 03:00?" and "when did this machine become not ready?".

## How it works

<!-- The sections between --8<-- markers are also on the site (docs/index.md, docs/quickstart.md): only absolute links in them. -->
<!-- --8<-- [start:how-it-works] -->
```
             watch (dynamic informers, the types the checks need)
 API server ───────────────────────────────────────────────────────▶ konmon run
                                                                    │
     ┌──────────────────────────────────────────────────────────────┤
     ▼                                                              ▼
 SQLite (konmon.db)                                         every --eval-interval:
   objects            latest version of every object        checks (TS/JS, goja)
   revisions          gzip copy of every real change          → findings table
   conditions         current conditions per object           → Alertmanager
   condition_history  one row per condition change
   findings           one row per period a problem was open
   usage              container CPU/memory per workload and hour
                      (metrics API, for suggest-requests)
```

- **Change detection ignores noise:** `resourceVersion`, `managedFields` and condition heartbeats (`lastHeartbeatTime`, `lastProbeTime`, `lastUpdateTime`) are not real changes. A revision or history row is only written if something else changed.
- **The types the checks need are watched; with the core checks that is nearly all of them,** since `conditions` runs on every type which has `status.conditions`, CRDs included. A type a check runs on (`match`) is stored; a type a check only reads (`reads`) stays in memory. Of Secrets and of the tokens of Rancher (`tokens`, `samltokens` and `clusterregistrationtokens` of `management.cattle.io`; API tokens are plain text while its feature token-hashing is off: the core check `rancher-token-hashing` reports that), checks get only the metadata (watched with the metadata API, so the API server never sends `data`; konmon drops the annotations which hold a copy of the object: last-applied-configuration, `objectset.rio.cattle.io/applied` of Fleet and Rancher, `kapp.k14s.io/original`), and only if a check names them: the core checks `secret-missing` and `secret-credential-expires-soon` do. For the latter konmon reads the data of Secrets every 10 minutes and keeps only the expiry times and names of the certificates and tokens in them (`--disable-check secret-missing,helm-release-stuck --credentials-interval=0` if konmon should not see Secrets at all; the interval 0 also disables the checks which read Secret data). Leases, EndpointSlices and `events.k8s.io` are not stored by default since they change all the time (`--exclude-resource`); a check can still read them, from memory (`controlplane-lease-stale` reads the Leases).
- **Deletions while konmon was down** are detected after the initial list of each type.
- **New CRDs** are picked up by re-running discovery (`--discovery-interval`).
- **Findings work like Prometheus alerts:** a finding is *pending* until it has been open for `--for`, then it *fires*. Firing alerts are re-sent on every evaluation; resolved alerts are sent for `--resend-resolved`.

<!-- --8<-- [end:how-it-works] -->
## Install

<!-- --8<-- [start:install] -->
```sh
go install github.com/guettli/konmon@latest
```

Or run it without installing: `go run github.com/guettli/konmon@latest <command>`.

Binaries for Linux, macOS and Windows are attached to every [release](https://github.com/guettli/konmon/releases), and every release is pushed as `ghcr.io/guettli/konmon:<version>` (and `:latest`).

<!-- --8<-- [end:install] -->
## Quick start

<!-- --8<-- [start:quickstart] -->
```sh
# What is wrong in the cluster right now? Severities are like log levels,
# each line starts with one: INFO, GUESS, UNKNOWN, WARN, CRIT, the most severe last.
# crit and warn alert, info (best practice) is hidden by default; GUESS is a
# condition type konmon does not know the healthy value of (never alerts).
# Exit code 1: warning or critical findings (or any finding of a named
# check); 2: some resource types could not be listed; 3: konmon could not check.
konmon check --context prod
konmon check --context prod --min-severity info   # also best practice
konmon check --context prod --min-severity crit   # only critical

# A check named as an argument shows and fails on its info findings too: a CI gate.
konmon check pod-evicted -n my-app

# What does a check report, why does it matter, how to fix it?
konmon checks explain pod-evicted

# Resources created by hand, not in git (like korphan): exit code 1 if there are any.
konmon orphaned -n my-app

# Wait until a condition is gone, or until all is healthy.
konmon check --while StillProvisioning && music
konmon check --while . --timeout 15m

# False positives (e.g. conditions of CRDs konmon does not know): fix them
# interactively; the answers go into a config file (.konmon.yaml without
# --config, created if missing).
konmon triage --context prod

# Monitor: keep the history and send alerts.
konmon run --db konmon.db --config konmon.yaml --alertmanager-url http://alertmanager:9093

# Browse it in the browser: findings, events, changes, workloads, nodes,
# volumes, the history of every object (http://127.0.0.1:8090, read-only).
# In a cluster: konmon run --web-listen=127.0.0.1:8090 and kubectl port-forward.
konmon web --db konmon.db

# What was wrong two hours ago? What happened to this object?
konmon findings --db konmon.db --at 2h
konmon history --db konmon.db -n kube-system pods/coredns-6799fbcd5-abcde

# Which certificates and tokens expire next?
konmon certs --context prod
konmon certs --within 30d   # exit code 1 if one expires within 30 days

# How full are the volumes? The fullest first, with the total, and the
# node disks. With the database of konmon run: when will they be full?
konmon volumes --context prod
konmon volumes --db konmon.db --sort full

# Can I drain this Node? PodDisruptionBudgets, and room for its Pods
# on the other Nodes (requests, affinity, local volumes, spread).
konmon drain-check worker-3 --context prod

# Which CPU and memory requests fit what the containers really use?
konmon suggest-requests --db konmon.db
konmon suggest-requests --context prod --live 30m -n my-app   # without a database
```
<!-- --8<-- [end:quickstart] -->

In a cluster: `kubectl apply -k 'github.com/guettli/konmon/deploy?ref=main'` to try it; for real use pin a release, see [Running in a cluster](docs/deploy.md).

## Documentation

- [Using konmon](docs/usage.md): `check`, `findings`, `history`, `web`, `drain-check`, `volumes`, `certs`, `suggest-requests`, the database
- [Checks](docs/checks.md): the core checks (each with [a page](docs/checks/csr-pending.md)), and how to write your own in TypeScript
- [Ignoring findings](docs/config.md): the config file, acknowledged problems, teaching condition polarity, escalating findings which stay, `konmon triage`, the life of a config file
- [Running in a cluster](docs/deploy.md): manifests, flags, alerts, memory
- [CLI reference](docs/cli/konmon.md) (generated)
- [Contributing](CONTRIBUTING.md)

## Improve konmon

konmon's knowledge about conditions grows with every report. If konmon reports something healthy, misses something, or does something wrong, please tell us. It takes a minute:

```sh
konmon report false-positive --check conditions --resource widgets.example.com \
  --condition Stalled --status True --reason Waiting
konmon report check-idea --title "detect expired certificates"
konmon report bug
```

Each prints a link to a prefilled GitHub issue (add `--open` to open it). Nothing is sent automatically, and object names and messages are left out; you see and edit everything before you submit. `konmon triage` prints the same link after you teach the polarity of a CRD condition. Or open an issue directly: [false positive](https://github.com/guettli/konmon/issues/new?template=false-positive.yml), [check idea](https://github.com/guettli/konmon/issues/new?template=check-idea.yml), [bug](https://github.com/guettli/konmon/issues/new?template=bug.yml).

## License

Apache License 2.0. konmon contains code ported from check-conditions, k8sgpt and Popeye, see [NOTICE](NOTICE).
