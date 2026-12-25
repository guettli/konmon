---
summary: "Nodes whose loss (a drain, an upgrade, a failure) leaves Pods unscheduled: konmon takes the Node away, places its Pods on the other Nodes like the scheduler would, and names the Pods which fit nowhere and why"
---

A cluster which runs fine today may have no room for the Pods of a Node once that Node is gone: during a node upgrade, a drain, or a failure. Every Node is tried, not only the largest: the worst one to lose is often the one with the most requests, or the only one some Pods may run on. The message names the Pods which fit nowhere and why (all of them in the detail `pods`).

The Pods which move are those a controller recreates. DaemonSet Pods, mirror (static) Pods, finished Pods and Pods being deleted do not move (Pods being deleted are gone soon, so they do not take room on the other Nodes either), nor Pods without a controller (`pod-unmanaged` reports them; a drain deletes them for good).

The Pods are placed one by one, the largest memory request first, on the first candidate Node in the order of their room before (most free share of CPU and memory first). One Node at a time is what counts: a Pod which requests 4 CPUs does not fit if no single Node has 4 free, however much is free in total. Pods which fit nowhere are tried again while others can be placed (Pod affinity to a Pod placed later). A Node is a candidate if the scheduler would take the Pod there:

- it is Ready, not cordoned, the Pod tolerates its `NoSchedule` and `NoExecute` taints and matches its `nodeSelector` and required node affinity;
- the node affinity of its bound PersistentVolumes (a local PV, a local-path volume, a disk of one zone) allows the Node;
- required Pod anti-affinity (both ways) and Pod affinity hold;
- topology spread constraints with `whenUnsatisfiable: DoNotSchedule` hold. The lost Node keeps counting as a domain with no Pods unless the constraint has `nodeTaintsPolicy: Honor`: a drained Node is cordoned, a failed one tainted, and with the default (`Ignore`) the scheduler counts it, so `maxSkew: 1` per hostname blocks the moved Pod;
- the requests (CPU, memory, extended resources, ephemeral storage) fit into what the other Pods leave unrequested, and a Pod slot is free (allocatable `pods`).

Not considered: host ports, preemption (priorities), the scoring of the scheduler, volume limits per Node, and Pending Pods which compete for the room. A finding is a likely outcome, not a sure one.

With a cluster autoscaler (a Pod named `cluster-autoscaler*`, or Karpenter's NodePools), what a new Node fixes is not reported: a lack of CPU, memory or Pod slots, anti-affinity and topology spread per hostname.

Nodes which are not Ready are not reported (other checks report their Pods). Neither is a cluster without another Node for workloads (Ready, not cordoned, without `NoSchedule` and `NoExecute` taints): with one such Node, its loss stops everything by design.

The simulation is expensive on large clusters, so `konmon run` runs it less often than other checks. Rollouts (surge Pods) and drains fill Nodes for a while, so a finding fires only when the next run still sees it.

Before draining a Node, check it ad hoc with `konmon drain-check NODE`, or:

```console
konmon check node-loss-capacity --check-param node-loss-capacity.node=NODE
```

## Fix

It depends on the reason in the message. A lack of CPU, memory or Pod slots: add a Node, or lower requests which are larger than the Pods use. Anti-affinity or topology spread per hostname: add a Node, or relax the rule (`preferredDuringSchedulingIgnoredDuringExecution`, `whenUnsatisfiable: ScheduleAnyway`, or `nodeTaintsPolicy: Honor` for the lost Node). A PersistentVolume bound to the Node: such a Pod can only run there, so plan for its downtime or use storage which other Nodes can attach.

## Parameters

- `node`: check only this Node; "" checks all Nodes. The Node is checked even if it is not Ready, or the only Node for workloads. `konmon drain-check` sets it.
- `topPods`: how many Pods the message names.
