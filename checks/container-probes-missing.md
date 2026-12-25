---
summary: "workloads whose Pods a Service sends traffic to, while the container serving it has no readiness probe: the Service sends traffic as soon as the process starts, before it can answer, and keeps sending it to a process which hangs"
from: [Popeye]
---

Without a readiness probe a container is ready as soon as it starts. A Service then sends traffic to it before the process can answer, and keeps sending traffic to a process which hangs.

The serving container is the one with the port which the Service's `targetPort` names or numbers. If no container declares a matching port (numeric ports need not be declared), the workload is reported only if none of its containers has a readiness probe: a Pod is ready only when all its containers are.

Not reported: workloads which no Service selects (operators, workers), Services with `publishNotReadyAddresses` (they send traffic to unready Pods on purpose, e.g. for peer discovery), and a missing liveness probe (one which is too strict restarts healthy containers). Only Deployments, StatefulSets and DaemonSets are checked: not Jobs, bare Pods, standalone ReplicaSets or Argo Rollouts.

The check is off by default: many apps start fast enough that it does not matter. Enable it with `--enable-check container-probes-missing`.

## Fix

Add a `readinessProbe` to the serving container, e.g. an HTTP or TCP probe of the port the Service uses.
