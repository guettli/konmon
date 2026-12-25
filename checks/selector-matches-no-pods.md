---
summary: "PodDisruptionBudgets and NetworkPolicies whose pod selector matches no Pod, and NetworkPolicy rules whose namespaceSelector matches no Namespace (the peer allows nothing): usually a typo or a leftover"
from:
  - k8sgpt
  - Popeye
---

A PodDisruptionBudget whose `spec.selector` matches no Pod in its namespace protects nothing. A NetworkPolicy whose `spec.podSelector` matches no Pod applies to nothing. A peer of an `ingress` or `egress` rule whose `namespaceSelector` matches no Namespace allows nothing. Usually the labels have a typo, or the workload was removed and the PDB or NetworkPolicy left behind.

An empty selector (all Pods, e.g. a default-deny policy; all Namespaces) is fine. The `podSelector` of a peer is not checked: allowing traffic from Pods which run only now and then (Jobs) is normal. The check compares with the Pods which exist now. A PodDisruptionBudget counts only Pods which have not finished: it protects nothing else. A NetworkPolicy counts the finished Pods of a Job, and the Pod templates of CronJobs which are not suspended; other finished Pods do not count: Failed (often Evicted) Pods of a removed workload stay until the Pod garbage collector deletes them, and would hide the leftover. A NetworkPolicy for Pods which run only now and then without a CronJob is reported while none runs.

## Fix

Compare the selector with the labels of the Pods (`kubectl get pods --show-labels`) or Namespaces (`kubectl get namespaces --show-labels`) and correct it, or delete the PDB or NetworkPolicy if its workload is gone.
