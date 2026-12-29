---
summary: StatefulSets and DaemonSets with fewer ready Pods than wanted
from: [k8sgpt]
---

Some Pods of the StatefulSet or DaemonSet are not ready: they crash, fail their readiness probe, wait for a volume, or cannot be scheduled. Deployments report this in their `Available` condition (the `conditions` check); StatefulSets and DaemonSets have no conditions, so this check counts their ready Pods.

The finding appears only after 10 minutes: an ordered StatefulSet start or a node reboot takes a while. A DaemonSet Pod on a NotReady node is also reported by the conditions of the Node.

During a rollout each step (a new number of updated Pods) starts the 10 minutes again, so a progressing rollout is not reported, but a stuck one (a new revision which crash-loops) is. The price: a firing alert resolves when a rollout starts or takes a step (e.g. when the fix is applied), and fires again after 10 minutes if the workload stays unready. A Pod which needs more than 10 minutes to get ready is reported on each step.

## Fix

Find the Pods which are not ready (`kubectl get pods -n NAMESPACE -o wide`) and look at their events and logs.
