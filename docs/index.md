<!-- Only for the site (mise run site): it includes sections of README.md. On GitHub, read README.md. -->

# konmon

**Kubernetes Condition Monitor: what is wrong in your cluster, now and at 03:00.**

No install needed, only Go and a kubeconfig:

```sh
go run github.com/guettli/konmon@latest check
```

It lists all resources once (every CRD included), prints what is unhealthy, and exits with 1 if
something is. Run it in the cluster, and it keeps the history and sends alerts.

<div class="grid cards" markdown>

-   :material-stethoscope:{ .lg .middle } **Check now**

    ---

    `konmon check`: unhealthy conditions of any resource, crash-looping containers, dangling
    references, full volumes, certificates which expire soon, and more.

    [:octicons-arrow-right-24: Install and quick start](quickstart.md)

-   :material-history:{ .lg .middle } **Look back**

    ---

    `konmon run` records every change in SQLite: what was wrong at 03:00, when did this Node
    become not ready? Browse it with `konmon web`.

    [:octicons-arrow-right-24: Using konmon](usage.md)

-   :material-language-typescript:{ .lg .middle } **Checks are files**

    ---

    Each check is a TypeScript (or JavaScript) file with its doc and its test cases. Yours work the same way,
    and one with the name of a core check replaces it.

    [:octicons-arrow-right-24: Checks](checks.md)

-   :material-bell-ring-outline:{ .lg .middle } **Alerts**

    ---

    Findings work like Prometheus alerts, pending then firing, and go to Alertmanager. Each
    alert links to the page of its check (on GitHub, for the release you run).

    [:octicons-arrow-right-24: Running in a cluster](deploy.md)

</div>

!!! tip "The docs of the checks come from the code"
    Every page under [Checks](checks.md) is generated from the check itself: its doc, its
    definition (severity, parameters, what it reads) and its test cases as examples. CI fails if a
    core check has no doc, a parameter the doc does not explain, or a parameter no test sets.

## Why conditions?

Conditions have one big advantage over logs and events: they show the current state, and a
warning disappears as soon as the desired state is reached. But `status.conditions` only shows
*now*. konmon records every change, so you can answer "what was wrong at 03:00?".

konmon is the successor of [check-conditions](https://github.com/guettli/check-conditions), see
[coming from check-conditions](usage.md#coming-from-check-conditions). Some core checks are
ported from [k8sgpt](https://github.com/k8sgpt-ai/k8sgpt) and
[Popeye](https://github.com/derailed/popeye).

## How it works

--8<-- "README.md:how-it-works"

## Improve konmon

If konmon reports something healthy, misses something, or does something wrong, please tell us:
`konmon report false-positive`, `konmon report check-idea` or `konmon report bug` prints a link
to a prefilled GitHub issue. Nothing is sent automatically. See
[Contributing](../CONTRIBUTING.md) for code.

konmon is open source, Apache License 2.0.
