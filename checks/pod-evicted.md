---
summary: evicted Pods (node pressure, preemption)
from: [k8sgpt]
---

The kubelet evicted the Pod because its node ran short of memory, disk or process IDs, or the scheduler preempted it to make room for a Pod with a higher priority. The message of the finding is the one of the eviction.

The finding is info and never alerts: the controller (Deployment, StatefulSet, Job …) has usually replaced the Pod already. The evicted Pod stays until garbage collection deletes it, by default only when there are more than 12,500 terminated Pods. The pressure itself shows up in the conditions of the Node (`MemoryPressure`, `DiskPressure`, `PIDPressure`), which the `conditions` check reports.

## Fix

Find out why the node was short of resources (the message names the resource), e.g. set memory requests that match the real use. Delete the evicted Pods when they disturb: `kubectl delete pod -n NAMESPACE NAME`.
