---
summary: "Pods which are not scheduled for lack of CPU or memory (\"Insufficient cpu/memory\") although a Node has room for them by the real use: the scheduler counts requests, never use"
---

The scheduler places a Pod by the requests of the Pods on a Node, never by their use. When the Pods on a Node request much more than they use, a new Pod does not fit although the Node is mostly idle. A finding is reported only after a few minutes, as the cluster autoscaler may add a Node meanwhile.

The finding names the Node, its unrequested and its unused share, the Pods with the largest requests above their use there, and requests which are easy to miss: requests set by a LimitRange (annotation `kubernetes.io/limit-ranger`), an init container which requests more than the containers, the Pod overhead of the RuntimeClass, and Pods being deleted which still count.

A real shortage (no Node has room by use either) is not reported here: the `conditions` check reports the Pod as `PodScheduled=False` anyway. Pods which also lack another resource (`Insufficient nvidia.com/gpu`, `Insufficient ephemeral-storage`) are skipped: lower CPU or memory requests do not help them.

The use is what the metrics API (metrics-server) reports for the containers, plus the Pod overhead; a Pod without a measurement counts with its requests. Without metrics-server the use equals the requests, so nothing is reported.

Nodes are candidates if they are Ready, not cordoned, their `NoSchedule` and `NoExecute` taints are tolerated, and they match the `nodeSelector` and the required node affinity of the Pod. Other constraints (Pod affinity, topology spread, ports, the zone of volumes) are not considered, so the Node named is a likely one, not a sure one. Nodes at their Pod limit (allocatable `pods`) and Nodes without an extended resource the Pod requests are left out.

## Fix

Lower the requests which are above the use; `konmon suggest-requests` suggests values.

## Parameters

- `headroomPercent`: the Pod fits by use only if this share of the Node stays unused after it.
- `topPods`: how many Pods with requests above their use the finding names.
