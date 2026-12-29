---
summary: "PodDisruptionBudgets which make `kubectl drain` hang right now: the eviction API refuses (429) to evict one of their Pods, and drain retries forever"
---

`kubectl drain` evicts the Pods of a node through the eviction API. When a PodDisruptionBudget allows no disruption, the API answers 429 and drain retries until it is stopped.

Only Pods drain waits for count: bound to a node, Running, not terminating, not a mirror Pod, not owned by a DaemonSet, and not an unready Pod the budget lets through (`unhealthyPodEvictionPolicy`). The finding names the nodes these Pods run on (also in the detail `nodes`), and the cause:

- the budget can never allow an eviction, even with all Pods healthy (`maxUnavailable: 0`, `minAvailable: 100%`, one replica with `minAvailable: 1`, ...);
- too few of its Pods are healthy right now;
- it counts no Pods (`expectedPods` 0: Pods without a controller, or neither `minAvailable` nor `maxUnavailable` set);
- the disruption controller cannot compute it (`SyncFailed`) or has not observed its spec yet.

The finding fires at the next evaluation, not after konmon's `--for`: a drain hangs as soon as this is true. Rollouts and drains themselves can open it for a while: too few Pods are healthy until the new ones are ready.

Before draining a node, check it ad hoc with `konmon drain-check NODE` (which also checks the room for its Pods), or:

```console
konmon check pdb-blocks-drain --check-param pdb-blocks-drain.node=NODE
```

## Fix

For a budget which never allows an eviction: run more replicas, or allow one disruption (`maxUnavailable: 1`). For too few healthy Pods: make the unhealthy Pods ready, or set `unhealthyPodEvictionPolicy: AlwaysAllow` so that unready Pods can be evicted. For a budget which counts no Pods: set `minAvailable` or `maxUnavailable`, or give the Pods a controller. For `SyncFailed`: read the message of the `DisruptionAllowed` condition.

## Parameters

- `node`: report only budgets with a blocking Pod on this node; "" reports all.
