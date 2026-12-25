---
summary: HorizontalPodAutoscalers whose scale target does not exist
from: [k8sgpt, Popeye]
---

The HorizontalPodAutoscaler names a Deployment, StatefulSet, ReplicaSet or ReplicationController in `spec.scaleTargetRef` which does not exist in its namespace, so it scales nothing. Often the workload was renamed or deleted, and the autoscaler was left behind.

Targets of other kinds (e.g. Argo Rollouts) are not checked.

## Fix

Correct `spec.scaleTargetRef` (kind and name), or delete the HorizontalPodAutoscaler if its workload is gone.
