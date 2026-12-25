---
summary: evicted Pods (node pressure, preemption)
from: [k8sgpt]
---

The kubelet evicted the Pod because its Node ran short of memory, disk or process IDs, or because the Pod exceeded its ephemeral-storage limit or the `sizeLimit` of an `emptyDir`. Pods which the scheduler preempts are deleted, not kept as evicted, so they are not reported. The message of the finding is the one of the eviction.

The finding is info and never alerts: the controller (Deployment, StatefulSet, Job …) has usually replaced the Pod already. The evicted Pod stays until garbage collection deletes it, by default only when there are more than 12,500 terminated Pods. The pressure itself shows up in the conditions of the Node (`MemoryPressure`, `DiskPressure`, `PIDPressure`), which the `conditions` check reports.

## Fix

Find out why the node was short of resources (the message names the resource), e.g. set memory requests that match the real use, or raise the Pod's ephemeral-storage limit or the `sizeLimit` of its `emptyDir`. Delete the evicted Pods when they disturb: `kubectl delete pod -n NAMESPACE NAME`.
