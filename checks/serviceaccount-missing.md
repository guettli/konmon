---
summary: "workloads whose Pods use a ServiceAccount which does not exist: the Pods cannot be created"
from: [Popeye]
---

The API server refuses a Pod whose `serviceAccountName` does not exist in its namespace. The controller of the workload (ReplicaSet, StatefulSet, DaemonSet, Job) keeps trying and fails; the error shows in its events, not in a Pod. Running Pods keep running, but no new ones come: a rollout, a scale-up or a replacement after a node failure creates none.

The ServiceAccount `default` is not checked: Kubernetes creates it in every namespace. Workloads which will not create Pods are not reported either: scaled to zero, suspended CronJobs, finished Jobs.

## Fix

Create the ServiceAccount, or correct `serviceAccountName` in the Pod template.
