---
summary: "Deployments and StatefulSets with more than one replica which no PodDisruptionBudget covers: a node drain (or a cluster autoscaler) may evict all their Pods at once if they share a Node or several Nodes are drained together"
from: [Popeye]
---

Several replicas protect against the loss of one Pod, but not against a drain which evicts them all. A PodDisruptionBudget makes the eviction API wait until enough Pods are ready elsewhere.

With one replica a budget cannot help: it would only block the drain (see `pdb-blocks-drain`). With a HorizontalPodAutoscaler its `minReplicas` counts, so the finding does not come and go with the load.

Whether a budget is useful (`minAvailable: 0`, `maxUnavailable: 100%`) is not judged: any budget which selects the Pods counts.

The check is off by default: many workloads tolerate a short outage. Enable it with `--enable-check workload-pdb-missing`.

## Fix

Add a PodDisruptionBudget which selects the Pods of the workload, e.g. with `maxUnavailable: 1`.
